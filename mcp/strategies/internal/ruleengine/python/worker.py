"""One disposable, offline interpreter per evaluation batch. JSON lines only."""
import ast
import ctypes
import json
import math
import resource
import sys

def isolate():
    # Finish imports and set hard limits before reading any user input.
    resource.setrlimit(resource.RLIMIT_CORE, (0, 0))
    resource.setrlimit(resource.RLIMIT_CPU, (60, 61))
    resource.setrlimit(resource.RLIMIT_FSIZE, (0, 0))
    if sys.implementation.name != 'cpython' or sys.version_info < (3, 9):
        raise RuntimeError('CPython 3.9 or newer required')
    if sys.platform == 'darwin':
        sandbox = ctypes.CDLL('/usr/lib/libsandbox.dylib')
        if sandbox.sandbox_init(b'(version 1)(deny default)', 0, None):
            raise RuntimeError('cannot apply macOS sandbox')
    elif sys.platform == 'linux':
        lib = ctypes.CDLL('libseccomp.so.2')
        lib.seccomp_init.restype = ctypes.c_void_p
        ctx = ctypes.c_void_p(lib.seccomp_init(0))  # kill on non-allowlisted calls
        if not ctx:
            raise RuntimeError('cannot create seccomp filter')
        for name in ('read write close exit exit_group brk mmap munmap mprotect mremap '
                     'madvise futex rt_sigreturn rt_sigaction rt_sigprocmask '
                     'clock_gettime getpid gettid sigaltstack sched_yield').split():
            nr = lib.seccomp_syscall_resolve_name(name.encode())
            if nr >= 0 and lib.seccomp_rule_add(ctx, 0x7fff0000, nr, 0):
                raise RuntimeError('cannot set seccomp rule')
        if lib.seccomp_load(ctx):
            raise RuntimeError('cannot enforce seccomp')
    else:
        raise RuntimeError('no supported process sandbox')


SAFE = {x.__name__: x for x in (abs, min, max, sum, round, len, range, enumerate, zip,
        sorted, reversed, all, any, float, int, bool, list, tuple, dict, math.sqrt,
        math.log, math.exp, math.floor, math.ceil, math.isfinite)}
METHODS = {'get','items','keys','values','append','pop','index','count','copy','setdefault'}
ALLOWED = (ast.Module, ast.FunctionDef, ast.arguments, ast.arg, ast.Return, ast.Expr,
           ast.Assign, ast.AugAssign, ast.If, ast.IfExp, ast.For, ast.Continue, ast.Break,
           ast.Name, ast.Load, ast.Store, ast.Constant, ast.Call, ast.keyword, ast.Attribute,
           ast.Dict, ast.List, ast.Tuple, ast.ListComp, ast.DictComp, ast.comprehension,
           ast.Subscript, ast.Slice, ast.BinOp, ast.UnaryOp, ast.BoolOp, ast.Compare,
           ast.Add, ast.Sub, ast.Mult, ast.Div, ast.FloorDiv, ast.Mod, ast.USub, ast.UAdd,
           ast.And, ast.Or, ast.Not, ast.Eq, ast.NotEq, ast.Lt, ast.LtE, ast.Gt, ast.GtE,
           ast.In, ast.NotIn, ast.Is, ast.IsNot)

def compile_strategy(src):
    tree = ast.parse(src, 'strategy.py')
    if not all(isinstance(n, ast.FunctionDef) for n in tree.body):
        raise ValueError('only function definitions are allowed at module scope')
    funcs = {n.name for n in tree.body}
    if 'on_bar' not in funcs or len(funcs) != len(tree.body):
        raise ValueError('define on_bar(ctx) once and use distinct helper names')
    for count, n in enumerate(ast.walk(tree)):
        if count > 4096 or not isinstance(n, ALLOWED):
            raise ValueError('unsupported syntax or size at line %s (%s)' %
                             (getattr(n,'lineno',0),type(n).__name__))
        if isinstance(n, ast.FunctionDef):
            a = n.args
            if (n not in tree.body or n.name.startswith('_') or n.name in SAFE or
                n.decorator_list or n.returns or a.defaults or a.kwonlyargs or
                a.posonlyargs or a.kwarg or a.vararg or (n.name=='on_bar' and len(a.args)!=1)):
                raise ValueError('use plain function signatures and on_bar(ctx)')
        if isinstance(n,ast.arg) and (n.annotation or n.arg.startswith('_')):
            raise ValueError('unsupported argument')
        if isinstance(n,ast.Name) and n.id.startswith('_'):
            raise ValueError('private names are disabled')
        if isinstance(n,ast.Attribute) and n.attr not in METHODS:
            raise ValueError('unsupported method '+n.attr)
        if isinstance(n,ast.Call):
            if isinstance(n.func,ast.Name) and n.func.id in (funcs | SAFE.keys()):
                continue
            if not isinstance(n.func,ast.Attribute):
                raise ValueError('unsupported function at line %d'%n.lineno)
        if isinstance(n,ast.Constant) and type(n.value) not in (int,float,str,bool,type(None)):
            raise ValueError('unsupported literal')
    return compile(ast.fix_missing_locations(NumericOps().visit(tree)), 'strategy.py', 'exec', dont_inherit=True)

class NumericOps(ast.NodeTransformer):
    # Avoid unbounded string/list repetition and format-string allocations.
    def visit_BinOp(self,n):
        self.generic_visit(n)
        if isinstance(n.op,(ast.Mult,ast.Mod)):
            return ast.copy_location(ast.Call(ast.Name('_numeric',ast.Load()),
                [n.left,n.right,ast.Constant(isinstance(n.op,ast.Mod))],[]),n)
        return n

    def visit_AugAssign(self,n):
        if isinstance(n.op,(ast.Mult,ast.Mod)):
            raise ValueError('use explicit numeric multiplication or remainder')
        return self.generic_visit(n)

def numeric(a,b,mod):
    if type(a) not in (int,float) or type(b) not in (int,float):
        raise ValueError('numeric inputs required')
    v=a%b if mod else a*b
    if isinstance(v,int) and v.bit_length()>1024:
        raise ValueError('integer too large')
    return v

def send(x):
    data=json.dumps(x,ensure_ascii=True,allow_nan=False,separators=(',',':'),sort_keys=True)
    if len(data)>65536:
        raise ValueError('output too large')
    print(data,flush=True)

def run():
    init=json.loads(sys.stdin.readline())
    code=compile_strategy(init['source'])
    history=[]
    symbols=tuple(init['symbols'])
    send({'ready':True,'python':sys.version.split()[0]})
    for line in sys.stdin:
        x=json.loads(line)
        for row in x.pop('rows'):
            history.append(tuple(tuple(a) if type(a)==list else a for a in row))
        history=history[-init['window']:]
        if len(history)!=init['window']:
            raise ValueError('missing history')
        x['bars']=tuple(history)
        x['symbols']=symbols
        x['block']=[]
        x['state']=json.loads(x['memory'] or '{}')
        x['params']=init['params'].copy()
        # No process-local variables carry decisions across observations.
        scope={'__builtins__':SAFE.copy(),'_numeric':numeric}
        exec(code,scope)
        weights=scope['on_bar'](x)
        if weights is not None and (type(weights)!=dict or any(
            k not in symbols or type(v) not in (int,float) or not math.isfinite(v)
            for k,v in weights.items())):
            raise ValueError('return None or a dictionary of finite symbol weights')
        if type(x['state'])!=dict or type(x['block'])!=list or any(k not in symbols for k in x['block']):
            raise ValueError('invalid state or blocked symbols')
        memory=json.dumps(x['state'],sort_keys=True,allow_nan=False,separators=(',',':'))
        if len(memory)>8192:
            raise ValueError('state exceeds 8 KiB')
        send({'weights':weights,'memory':memory,'block':x['block']})

try:
    if sys.platform=='linux':
        resource.setrlimit(resource.RLIMIT_AS,(256<<20,256<<20))

    isolate()
    run()
except BaseException as e:
    send({'error':type(e).__name__+' '+str(e)[:300]})
