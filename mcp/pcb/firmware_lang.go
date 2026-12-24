package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Values, tokens and the parser of the behavioral Arduino runtime.

// ---- values ----

type fwKind uint8

const (
	fwInt    fwKind = iota
	fwFloat         // float or double; bits is 32 or 64
	fwText          // String, or a char* literal when literal is set
	fwObject        // a library object: only its known methods work
	fwVoid
)

type fwType struct {
	kind     fwKind
	bits     int // int: 1 (bool), 8, 16, 32, 64; float: 32, 64
	unsigned bool
	char     bool // prints as a character
	literal  bool // const char*
	auto     bool // takes the type of its initializer
	opaque   bool // a type the runtime does not model
	ref      bool
	static   bool
}

type fwValue struct {
	t fwType
	i int64
	f float64
	s string
}

var (
	fwBool  = fwType{kind: fwInt, bits: 1}
	fwLong  = fwType{kind: fwInt, bits: 32}
	fwULong = fwType{kind: fwInt, bits: 32, unsigned: true}
)

func fwIntValue(t fwType, v int64) fwValue { return fwValue{t: t, i: wrapFirmwareInt(t, v)} }

func fwBoolValue(v bool) fwValue {
	if v {
		return fwValue{t: fwBool, i: 1}
	}
	return fwValue{t: fwBool}
}

func fwStringValue(s string) fwValue { return fwValue{t: fwType{kind: fwText}, s: s} }

func wrapFirmwareInt(t fwType, v int64) int64 {
	switch {
	case t.bits == 1:
		if v != 0 {
			return 1
		}
		return 0
	case t.bits >= 64:
		return v
	case t.unsigned:
		return v & (1<<uint(t.bits) - 1)
	default:
		shift := uint(64 - t.bits)
		return v << shift >> shift
	}
}

func (v fwValue) number() float64 {
	if v.t.kind == fwFloat {
		return v.f
	}
	if v.t.unsigned && v.t.bits >= 64 {
		return float64(uint64(v.i))
	}
	return float64(v.i)
}

// ---- tokens ----

type fwToken struct {
	kind string // num | ident | str | op
	text string
	val  fwValue
}

// tokenize reads one expression or statement. Number types follow the
// board: int is 16 bits on AVR.
func (s *firmwareRuntimeState) tokenize(expr string) ([]fwToken, error) {
	tokens := []fwToken{}
	for i := 0; i < len(expr); {
		c := expr[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c >= '0' && c <= '9' || c == '.' && i+1 < len(expr) && expr[i+1] >= '0' && expr[i+1] <= '9':
			j := i
			for j < len(expr) && (isFirmwareWordByte(expr[j]) || expr[j] == '.' || (expr[j] == '-' || expr[j] == '+') && (expr[j-1] == 'e' || expr[j-1] == 'E') && !strings.HasPrefix(strings.ToLower(expr[i:j]), "0x")) {
				j++
			}
			value, err := s.numberLiteral(expr[i:j])
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, fwToken{kind: "num", text: expr[i:j], val: value})
			i = j
		case isFirmwareWordByte(c):
			j := i
			for j < len(expr) && (isFirmwareWordByte(expr[j]) || expr[j] == '.' && j+1 < len(expr) && isFirmwareWordByte(expr[j+1])) {
				j++
			}
			tokens = append(tokens, fwToken{kind: "ident", text: expr[i:j]})
			i = j
		case c == '"' || c == '\'':
			j := i + 1
			for j < len(expr) && expr[j] != c {
				if expr[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(expr) {
				return nil, fmt.Errorf("unterminated literal")
			}
			text, err := unquoteFirmware(expr[i+1 : j])
			if err != nil {
				return nil, err
			}
			i = j + 1
			if c == '\'' {
				if len(text) != 1 {
					return nil, fmt.Errorf("character literal must hold one byte")
				}
				tokens = append(tokens, fwToken{kind: "num", val: fwIntValue(s.charType(), int64(text[0]))})
				continue
			}
			// Adjacent string literals join.
			if n := len(tokens); n > 0 && tokens[n-1].kind == "str" {
				tokens[n-1].val.s += text
				continue
			}
			tokens = append(tokens, fwToken{kind: "str", val: fwValue{t: fwType{kind: fwText, literal: true}, s: text}})
		default:
			op := ""
			for _, candidate := range []string{"<<=", ">>=", "||", "&&", "==", "!=", "<=", ">=", "<<", ">>", "++", "--", "+=", "-=", "*=", "/=", "%=", "|=", "&=", "^="} {
				if strings.HasPrefix(expr[i:], candidate) {
					op = candidate
					break
				}
			}
			if op == "" {
				if !strings.ContainsRune("+-*/%!<>()&|^?:,~=.", rune(c)) {
					return nil, fmt.Errorf("unexpected %q", string(c))
				}
				op = string(c)
			}
			tokens = append(tokens, fwToken{kind: "op", text: op})
			i += len(op)
		}
	}
	return tokens, nil
}

func isFirmwareWordByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func unquoteFirmware(body string) (string, error) {
	if !strings.Contains(body, `\`) {
		return body, nil
	}
	var b strings.Builder
	for i := 0; i < len(body); i++ {
		if body[i] != '\\' || i+1 >= len(body) {
			b.WriteByte(body[i])
			continue
		}
		i++
		switch c := body[i]; c {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case '\\', '"', '\'', '?':
			b.WriteByte(c)
		case 'x':
			j := i + 1
			for j < len(body) && strings.ContainsRune("0123456789abcdefABCDEF", rune(body[j])) {
				j++
			}
			value, err := strconv.ParseUint(body[i+1:j], 16, 8)
			if err != nil {
				return "", fmt.Errorf("bad escape")
			}
			b.WriteByte(byte(value))
			i = j - 1
		default:
			if c < '0' || c > '7' {
				return "", fmt.Errorf("bad escape")
			}
			j := i
			for j < len(body) && j < i+3 && body[j] >= '0' && body[j] <= '7' {
				j++
			}
			value, err := strconv.ParseUint(body[i:j], 8, 8)
			if err != nil {
				return "", fmt.Errorf("bad escape")
			}
			b.WriteByte(byte(value))
			i = j - 1
		}
	}
	return b.String(), nil
}

func (s *firmwareRuntimeState) numberLiteral(text string) (fwValue, error) {
	lower := strings.ToLower(text)
	hex := strings.HasPrefix(lower, "0x")
	if !hex && strings.ContainsAny(lower, ".e") {
		t := s.doubleType()
		if strings.HasSuffix(lower, "f") {
			t, lower = fwType{kind: fwFloat, bits: 32}, strings.TrimSuffix(lower, "f")
		}
		value, err := strconv.ParseFloat(strings.TrimSuffix(lower, "l"), 64)
		if err != nil {
			return fwValue{}, fmt.Errorf("bad number %q", text)
		}
		return s.toFloat(value, t.bits), nil
	}
	digits := strings.TrimRight(lower, "ul")
	suffix := lower[len(digits):]
	base := 10
	switch {
	case hex:
		digits, base = digits[2:], 16
	case strings.HasPrefix(digits, "0b"):
		digits, base = digits[2:], 2
	case len(digits) > 1 && digits[0] == '0':
		digits, base = digits[1:], 8
	}
	value, err := strconv.ParseUint(digits, base, 64)
	if err != nil {
		return fwValue{}, fmt.Errorf("bad number %q", text)
	}
	unsigned := strings.Contains(suffix, "u")
	bits := s.intBits
	switch strings.Count(suffix, "l") {
	case 1:
		bits = 32
	case 2:
		bits = 64
	}
	// The literal takes the first type that holds it; only hex, octal and
	// binary literals may become unsigned on their own.
	for ; bits <= 64; bits *= 2 {
		if !unsigned && value <= 1<<uint(bits-1)-1 {
			return fwValue{t: fwType{kind: fwInt, bits: bits}, i: int64(value)}, nil
		}
		if (unsigned || base != 10) && (bits == 64 || value < 1<<uint(bits)) {
			return fwValue{t: fwType{kind: fwInt, bits: bits, unsigned: true}, i: int64(value)}, nil
		}
	}
	return fwValue{}, fmt.Errorf("number %q is too large", text)
}

// ---- expressions ----

// fwNode is a parsed expression or declaration. op selects the meaning; bad
// nodes count as unsupported when they run, not when they are parsed.
type fwNode struct {
	op   string // num var call method unary binary assign incr postincr ternary cast seq decl bad
	text string // operator, name, or the source text of a bad node
	val  fwValue
	typ  fwType
	kids []*fwNode
}

const fwMaxNesting = 200 // nested parentheses and operators

type fwParser struct {
	tokens []fwToken
	pos    int
	depth  int
	state  *firmwareRuntimeState
}

type fwParseError string

func (p *fwParser) fail(format string, args ...any) {
	panic(fwParseError(fmt.Sprintf(format, args...)))
}

// parseCode parses one simple statement (declaration or expression) or, with
// expression set, one expression. It never fails: code outside the supported
// subset becomes a bad node.
func (s *firmwareRuntimeState) parseCode(text string, expression bool) (node *fwNode) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	bad := &fwNode{op: "bad", text: shortLabel(text, 80)}
	tokens, err := s.tokenize(text)
	if err == nil {
		tokens, err = s.expandMacros(tokens, nil)
	}
	if err != nil {
		return bad
	}
	if len(tokens) == 0 {
		return nil // a macro that expands to nothing
	}
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(fwParseError); !ok {
				panic(r)
			}
			node = bad
		}
	}()
	p := &fwParser{tokens: tokens, state: s}
	if !expression {
		if node = p.declaration(); node != nil {
			return node
		}
	}
	node = p.sequence()
	if p.pos < len(p.tokens) {
		p.fail("trailing tokens")
	}
	return node
}

// expandMacros replaces object-like #define names, as the preprocessor does.
func (s *firmwareRuntimeState) expandMacros(tokens []fwToken, active []string) ([]fwToken, error) {
	out := make([]fwToken, 0, len(tokens))
	for _, token := range tokens {
		body, ok := s.macros[token.text]
		if token.kind != "ident" || !ok || containsString(active, token.text) {
			out = append(out, token)
			continue
		}
		if len(active) > 32 {
			return nil, fmt.Errorf("macro nesting too deep")
		}
		inner, err := s.tokenize(body)
		if err != nil {
			return nil, err
		}
		if inner, err = s.expandMacros(inner, append(active, token.text)); err != nil {
			return nil, err
		}
		out = append(out, inner...)
		if s.expanded += len(inner); s.expanded > 1_000_000 {
			return nil, fmt.Errorf("macro expansion too long")
		}
	}
	return out, nil
}

func (p *fwParser) peek() *fwToken {
	if p.pos < len(p.tokens) {
		return &p.tokens[p.pos]
	}
	return nil
}

func (p *fwParser) isOp(offset int, text string) bool {
	i := p.pos + offset
	return i < len(p.tokens) && p.tokens[i].kind == "op" && p.tokens[i].text == text
}

func (p *fwParser) isIdent(offset int) bool {
	i := p.pos + offset
	return i < len(p.tokens) && p.tokens[i].kind == "ident"
}

func (p *fwParser) accept(ops ...string) string {
	for _, op := range ops {
		if p.isOp(0, op) {
			p.pos++
			return op
		}
	}
	return ""
}

func (p *fwParser) expect(op string) {
	if p.accept(op) == "" {
		p.fail("expected %s", op)
	}
}

func (p *fwParser) enter() {
	if p.depth++; p.depth > fwMaxNesting {
		p.fail("expression nested too deeply")
	}
}

// typeName reads a built-in type: const unsigned long, uint8_t, const char*.
// ok is false, with nothing consumed, when the next tokens are not a type.
func (p *fwParser) typeName() (t fwType, ok bool) {
	start := p.pos
	s := p.state
	base, longs, unsigned, signed, static := "", 0, false, false, false
loop:
	for p.isIdent(0) {
		switch word := p.tokens[p.pos].text; word {
		case "const", "volatile", "constexpr", "register", "inline", "PROGMEM":
		case "static":
			static = true
		case "unsigned":
			unsigned = true
		case "signed":
			signed = true
		case "long":
			longs++
		case "short", "int", "char", "float", "double", "bool", "boolean", "byte", "word", "size_t", "String", "auto", "void",
			"uint8_t", "uint16_t", "uint32_t", "uint64_t", "int8_t", "int16_t", "int32_t", "int64_t":
			if base != "" && !(base == "short" && word == "int") {
				break loop
			}
			if base == "" {
				base = word
			}
		default:
			break loop
		}
		p.pos++
	}
	t = fwType{kind: fwInt, bits: s.intBits, unsigned: unsigned, static: static}
	switch base {
	case "":
		if longs == 0 && !unsigned && !signed {
			p.pos = start
			return fwType{}, false
		}
	case "short", "int16_t":
		t.bits = 16
	case "char":
		t.bits, t.char, t.unsigned = 8, !unsigned && !signed, unsigned || !signed && !s.avr
	case "int8_t":
		t.bits = 8
	case "byte", "uint8_t":
		t.bits, t.unsigned = 8, true
	case "word", "uint16_t":
		t.bits, t.unsigned = 16, true
	case "int32_t":
		t.bits = 32
	case "uint32_t":
		t.bits, t.unsigned = 32, true
	case "int64_t":
		t.bits = 64
	case "uint64_t":
		t.bits, t.unsigned = 64, true
	case "size_t":
		t.unsigned = true
	case "bool", "boolean":
		t.bits = 1
	case "float":
		t = fwType{kind: fwFloat, bits: 32, static: static}
	case "double":
		t = s.doubleType()
		t.static = static
	case "String":
		t = fwType{kind: fwText, static: static}
	case "auto":
		t = fwType{kind: fwObject, auto: true, static: static}
	case "void":
		t = fwType{kind: fwVoid, static: static}
	}
	if longs > 0 && t.kind == fwInt {
		t.bits = 32
		if longs > 1 {
			t.bits = 64
		}
	}
	for {
		if p.accept("*") != "" {
			if base != "char" || t.kind == fwText {
				t = fwType{kind: fwObject, opaque: true}
			} else {
				t = fwType{kind: fwText, literal: true, static: static}
			}
		} else if p.accept("&") != "" {
			t.ref = true
		} else if p.isIdent(0) && p.tokens[p.pos].text == "const" {
			p.pos++
		} else {
			return t, true
		}
	}
}

// declaration parses `type a = 1, b;` and library objects such as
// `DHT dht(PIN, DHT22)`. It returns nil when the statement is an expression.
func (p *fwParser) declaration() *fwNode {
	t, known := p.typeName()
	if known && !p.isIdent(0) {
		p.pos = 0 // String("a") and int(x) start expressions
		return nil
	}
	if !known {
		if !p.isIdent(0) || !p.isIdent(1) {
			return nil
		}
		switch p.tokens[0].text {
		case "delete", "new", "goto", "throw", "case", "default", "struct", "class", "enum", "union", "typedef", "using", "template", "extern", "namespace", "return", "else":
			p.fail("unsupported keyword")
		}
		p.pos++
		t = fwType{kind: fwObject, opaque: true}
	}
	if t.kind == fwVoid && !p.isOp(1, "(") || t.ref {
		p.fail("unsupported declaration")
	}
	seq := &fwNode{op: "seq"}
	for {
		if !p.isIdent(0) || strings.Contains(p.tokens[p.pos].text, ".") {
			p.fail("expected a name")
		}
		node := &fwNode{op: "decl", text: p.tokens[p.pos].text, typ: t}
		p.pos++
		switch {
		case p.accept("=") != "":
			node.kids = []*fwNode{p.assignment()}
		case p.accept("(") != "":
			if t.opaque || t.kind == fwVoid || p.prototype() {
				// A library object needs no constructor state, and a
				// prototype declares nothing to run.
				p.skipParens()
				if !t.opaque {
					node = nil
				}
			} else {
				node.kids = []*fwNode{p.assignment()}
				p.expect(")")
			}
		}
		if node != nil {
			seq.kids = append(seq.kids, node)
		}
		if p.accept(",") == "" {
			break
		}
	}
	if p.pos < len(p.tokens) {
		p.fail("trailing tokens")
	}
	return seq
}

// prototype reports whether the parenthesis just opened holds parameters
// (int add(int a)) rather than an initial value (int x(5)).
func (p *fwParser) prototype() bool {
	if p.isOp(0, ")") {
		return true
	}
	start := p.pos
	_, isType := p.typeName()
	cast := isType && p.isOp(0, "(")
	p.pos = start
	return isType && !cast
}

func (p *fwParser) skipParens() {
	for depth := 1; depth > 0; p.pos++ {
		if p.pos >= len(p.tokens) {
			p.fail("unterminated parenthesis")
		}
		if p.isOp(0, "(") {
			depth++
		} else if p.isOp(0, ")") {
			depth--
		}
	}
}

func (p *fwParser) sequence() *fwNode {
	first := p.assignment()
	if !p.isOp(0, ",") {
		return first
	}
	seq := &fwNode{op: "seq", kids: []*fwNode{first}}
	for p.accept(",") != "" {
		seq.kids = append(seq.kids, p.assignment())
	}
	return seq
}

func (p *fwParser) assignment() *fwNode {
	p.enter()
	defer func() { p.depth-- }()
	left := p.ternary()
	if op := p.accept("=", "+=", "-=", "*=", "/=", "%=", "|=", "&=", "^=", "<<=", ">>="); op != "" {
		if left.op != "var" {
			p.fail("cannot assign to this expression")
		}
		return &fwNode{op: "assign", text: strings.TrimSuffix(op, "="), kids: []*fwNode{left, p.assignment()}}
	}
	return left
}

func (p *fwParser) ternary() *fwNode {
	cond := p.binary(0)
	if p.accept("?") == "" {
		return cond
	}
	a := p.assignment()
	p.expect(":")
	return &fwNode{op: "ternary", kids: []*fwNode{cond, a, p.assignment()}}
}

var fwBinaryLevels = [][]string{{"||"}, {"&&"}, {"|"}, {"^"}, {"&"}, {"==", "!="}, {"<", "<=", ">", ">="}, {"<<", ">>"}, {"+", "-"}, {"*", "/", "%"}}

func (p *fwParser) binary(level int) *fwNode {
	if level >= len(fwBinaryLevels) {
		return p.unary()
	}
	left := p.binary(level + 1)
	for length := 0; ; length++ {
		op := p.accept(fwBinaryLevels[level]...)
		if op == "" {
			return left
		}
		// Left-associative chains nest to the left; bound them too, since
		// evaluation recurses.
		if length > 5_000 {
			p.fail("expression too long")
		}
		left = &fwNode{op: "binary", text: op, kids: []*fwNode{left, p.binary(level + 1)}}
	}
}

func (p *fwParser) unary() *fwNode {
	p.enter()
	defer func() { p.depth-- }()
	if op := p.accept("-", "+", "!", "~"); op != "" {
		return &fwNode{op: "unary", text: op, kids: []*fwNode{p.unary()}}
	}
	if op := p.accept("++", "--"); op != "" {
		target := p.unary()
		if target.op != "var" {
			p.fail("cannot change this expression")
		}
		return &fwNode{op: "incr", text: op[:1], kids: []*fwNode{target}}
	}
	return p.postfix(p.primary())
}

func (p *fwParser) postfix(node *fwNode) *fwNode {
	for {
		if op := p.accept("++", "--"); op != "" {
			if node.op != "var" {
				p.fail("cannot change this expression")
			}
			return &fwNode{op: "postincr", text: op[:1], kids: []*fwNode{node}}
		}
		if p.accept(".") == "" {
			return node
		}
		if !p.isIdent(0) || !p.isOp(1, "(") {
			p.fail("unsupported member")
		}
		name := p.tokens[p.pos].text
		p.pos += 2
		node = &fwNode{op: "method", text: name, kids: append([]*fwNode{node}, p.arguments()...)}
	}
}

func (p *fwParser) arguments() []*fwNode {
	args := []*fwNode{}
	if p.accept(")") != "" {
		return args
	}
	for {
		args = append(args, p.assignment())
		if p.accept(",") == "" {
			break
		}
	}
	p.expect(")")
	return args
}

func (p *fwParser) primary() *fwNode {
	t := p.peek()
	if t == nil {
		p.fail("unexpected end")
	}
	switch t.kind {
	case "num", "str":
		p.pos++
		return &fwNode{op: "num", val: t.val}
	case "op":
		if p.accept("(") != "" {
			// C-style casts: (int)x, (unsigned long)(y)
			if cast, ok := p.typeName(); ok {
				p.expect(")")
				return &fwNode{op: "cast", typ: cast, kids: []*fwNode{p.unary()}}
			}
			node := p.sequence()
			p.expect(")")
			return node
		}
	case "ident":
		if cast, ok := p.typeName(); ok {
			p.expect("(")
			args := p.arguments()
			if cast.kind == fwText {
				return &fwNode{op: "call", text: "String", kids: args}
			}
			if len(args) != 1 {
				p.fail("a conversion takes one value")
			}
			return &fwNode{op: "cast", typ: cast, kids: args}
		}
		p.pos++
		if p.accept("(") != "" {
			return &fwNode{op: "call", text: t.text, kids: p.arguments()}
		}
		return &fwNode{op: "var", text: t.text}
	}
	p.fail("unexpected token %q", t.text)
	return nil
}

// ---- conversions and arithmetic ----

func (s *firmwareRuntimeState) doubleType() fwType {
	if s.avr {
		return fwType{kind: fwFloat, bits: 32}
	}
	return fwType{kind: fwFloat, bits: 64}
}

func (s *firmwareRuntimeState) charType() fwType {
	return fwType{kind: fwInt, bits: 8, char: true, unsigned: !s.avr}
}

func (s *firmwareRuntimeState) intType() fwType { return fwType{kind: fwInt, bits: s.intBits} }

func (s *firmwareRuntimeState) toFloat(v float64, bits int) fwValue {
	if bits == 32 {
		v = float64(float32(v))
	}
	return fwValue{t: fwType{kind: fwFloat, bits: bits}, f: v}
}

// convert applies the C++ conversion for assigning v to a variable of type t.
func (s *firmwareRuntimeState) convert(v fwValue, t fwType) fwValue {
	t.static, t.ref = false, false
	if t.auto {
		return v
	}
	switch t.kind {
	case fwObject, fwVoid:
		return fwValue{t: fwType{kind: fwObject}}
	case fwText:
		if v.t.kind == fwText {
			if !t.literal || v.t.literal {
				v.t.literal = t.literal
				return v
			}
			s.unsupported("unsupported conversion from String to char*")
			return fwValue{t: t}
		}
		if t.literal || v.t.kind != fwInt || !v.t.char {
			s.unsupported("unsupported conversion of a value to text; use String(value)")
			return fwValue{t: t}
		}
		return fwStringValue(string([]byte{byte(v.i)}))
	}
	if v.t.kind == fwText || v.t.kind == fwObject || v.t.kind == fwVoid {
		s.unsupported("unsupported use of text or a library object as a number")
		return fwValue{t: t}
	}
	if t.kind == fwFloat {
		return s.toFloat(v.number(), t.bits)
	}
	if v.t.kind != fwFloat {
		return fwIntValue(t, v.i)
	}
	if t.bits == 1 {
		return fwBoolValue(v.f != 0)
	}
	whole := math.Trunc(v.f)
	if math.IsNaN(v.f) || whole >= math.MaxInt64 || whole <= math.MinInt64 {
		s.unsupported("a float that does not fit was converted to an integer")
		return fwValue{t: t}
	}
	out := fwIntValue(t, int64(whole))
	if out.i != int64(whole) {
		s.unsupported("a float that does not fit was converted to an integer")
	}
	return out
}

func (s *firmwareRuntimeState) truth(v fwValue) bool {
	switch v.t.kind {
	case fwInt:
		return v.i != 0
	case fwFloat:
		return v.f != 0
	}
	s.unsupported("unsupported condition on text or a library object")
	return false
}

func (s *firmwareRuntimeState) promote(t fwType) fwType {
	if t.bits < s.intBits {
		return s.intType()
	}
	return fwType{kind: fwInt, bits: t.bits, unsigned: t.unsigned}
}

// common is the type two numbers are converted to before an operation.
func (s *firmwareRuntimeState) common(a, b fwType) fwType {
	if a.kind == fwFloat || b.kind == fwFloat {
		bits := 32
		if a.kind == fwFloat && a.bits == 64 || b.kind == fwFloat && b.bits == 64 {
			bits = 64
		}
		return fwType{kind: fwFloat, bits: bits}
	}
	a, b = s.promote(a), s.promote(b)
	if a.bits == b.bits {
		a.unsigned = a.unsigned || b.unsigned
		return a
	}
	if a.bits > b.bits {
		return a
	}
	return b
}

func (s *firmwareRuntimeState) operate(op string, a, b fwValue) fwValue {
	if a.t.kind == fwText || b.t.kind == fwText {
		return s.operateText(op, a, b)
	}
	if a.t.kind > fwFloat || b.t.kind > fwFloat {
		s.unsupported("unsupported use of a library object in an expression")
		return fwValue{t: s.intType()}
	}
	if op == "<<" || op == ">>" {
		if a.t.kind == fwFloat || b.t.kind == fwFloat {
			s.unsupported("unsupported shift of a float")
			return fwValue{t: s.intType()}
		}
		t := s.promote(a.t)
		if b.i < 0 || b.i >= int64(t.bits) {
			s.unsupported(fmt.Sprintf("shift by %d is outside the %d-bit type", b.i, t.bits))
			return fwValue{t: t}
		}
		left := wrapFirmwareInt(t, a.i)
		if op == "<<" {
			return fwIntValue(t, left<<uint(b.i))
		}
		if t.unsigned && t.bits == 64 {
			return fwIntValue(t, int64(uint64(left)>>uint(b.i)))
		}
		return fwIntValue(t, left>>uint(b.i))
	}
	t := s.common(a.t, b.t)
	if t.kind == fwFloat {
		x, y := s.toFloat(a.number(), t.bits).f, s.toFloat(b.number(), t.bits).f
		switch op {
		case "+":
			return s.toFloat(x+y, t.bits)
		case "-":
			return s.toFloat(x-y, t.bits)
		case "*":
			return s.toFloat(x*y, t.bits)
		case "/":
			return s.toFloat(x/y, t.bits)
		case "==":
			return fwBoolValue(x == y)
		case "!=":
			return fwBoolValue(x != y)
		case "<":
			return fwBoolValue(x < y)
		case "<=":
			return fwBoolValue(x <= y)
		case ">":
			return fwBoolValue(x > y)
		case ">=":
			return fwBoolValue(x >= y)
		}
		s.unsupported("unsupported operator " + op + " on a float")
		return fwValue{t: t}
	}
	x, y := wrapFirmwareInt(t, a.i), wrapFirmwareInt(t, b.i)
	less := x < y
	if t.unsigned {
		less = uint64(x) < uint64(y)
	}
	switch op {
	case "+":
		return fwIntValue(t, x+y)
	case "-":
		return fwIntValue(t, x-y)
	case "*":
		return fwIntValue(t, x*y)
	case "/", "%":
		if y == 0 {
			s.unsupported("integer division by zero")
			return fwValue{t: t}
		}
		if t.unsigned {
			if op == "/" {
				return fwIntValue(t, int64(uint64(x)/uint64(y)))
			}
			return fwIntValue(t, int64(uint64(x)%uint64(y)))
		}
		if op == "/" {
			return fwIntValue(t, x/y)
		}
		return fwIntValue(t, x%y)
	case "|":
		return fwIntValue(t, x|y)
	case "^":
		return fwIntValue(t, x^y)
	case "&":
		return fwIntValue(t, x&y)
	case "==":
		return fwBoolValue(x == y)
	case "!=":
		return fwBoolValue(x != y)
	case "<":
		return fwBoolValue(less)
	case "<=":
		return fwBoolValue(less || x == y)
	case ">":
		return fwBoolValue(!less && x != y)
	default: // >=
		return fwBoolValue(!less)
	}
}

func (s *firmwareRuntimeState) operateText(op string, a, b fwValue) fwValue {
	// Two char* values compare and add as pointers, not as text.
	isString := func(v fwValue) bool { return v.t.kind == fwText && !v.t.literal }
	if isString(a) || isString(b) {
		both := a.t.kind == fwText && b.t.kind == fwText
		switch {
		case op == "+":
			left, ok1 := s.textOf(a)
			right, ok2 := s.textOf(b)
			if ok1 && ok2 {
				return s.makeString(left, right)
			}
		case both && op == "==":
			return fwBoolValue(a.s == b.s)
		case both && op == "!=":
			return fwBoolValue(a.s != b.s)
		case both && op == "<":
			return fwBoolValue(a.s < b.s)
		case both && op == ">":
			return fwBoolValue(a.s > b.s)
		}
	}
	s.unsupported("unsupported operator " + op + " on text; char* values need String()")
	return fwStringValue("")
}

// textOf is the text of a value as String(value) or print(value) gives it.
func (s *firmwareRuntimeState) textOf(v fwValue) (string, bool) {
	switch v.t.kind {
	case fwText:
		return v.s, true
	case fwFloat:
		return arduinoFloat(v.f, 2), true
	case fwInt:
		if v.t.char {
			return string([]byte{byte(v.i)}), true
		}
		return s.intText(v, 10), true
	}
	s.unsupported("unsupported text of a library object")
	return "", false
}

func (s *firmwareRuntimeState) intText(v fwValue, base int) string {
	if v.t.unsigned || base != 10 {
		// print(value, HEX) shows a negative number as unsigned long.
		bits := max(v.t.bits, 32)
		return strings.ToUpper(strconv.FormatUint(uint64(wrapFirmwareInt(fwType{bits: bits, unsigned: true}, v.i)), base))
	}
	return strconv.FormatInt(v.i, 10)
}

// arduinoFloat formats like Print::printFloat: round half up, fixed digits.
func arduinoFloat(v float64, digits int) string {
	switch {
	case math.IsNaN(v):
		return "nan"
	case math.IsInf(v, 0):
		return "inf"
	case math.Abs(v) > 4294967040:
		return "ovf"
	}
	sign := ""
	if v < 0 {
		sign, v = "-", -v
	}
	v += 0.5 / math.Pow10(digits)
	whole := math.Floor(v)
	out := sign + strconv.FormatFloat(whole, 'f', 0, 64)
	if digits == 0 {
		return out
	}
	rest := v - whole
	var b strings.Builder
	b.WriteString(out + ".")
	for i := 0; i < digits; i++ {
		rest *= 10
		digit := math.Min(9, math.Floor(rest))
		b.WriteByte('0' + byte(digit))
		rest -= digit
	}
	return b.String()
}
