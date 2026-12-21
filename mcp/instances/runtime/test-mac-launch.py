"""Opt-in integration test. Pass a locally built Media Executor executable.
Uses the caller's GUI launchd domain and a temp directory. No sudo or SSH.
"""
import getpass
import hashlib
import http.client
import io
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import sys
import tarfile
import tempfile
import time

here = Path(__file__).parent
exe = Path(sys.argv[1]).read_bytes()
uid = os.getuid()
assert uid and sys.platform == 'darwin'
domain = f'gui/{uid}'
token = secrets.token_hex(32)
with tempfile.TemporaryDirectory(dir='/private/tmp') as tmp:
    base = Path(tmp) / 'install'
    script = (here / 'mac-service.pl').read_text()
    script = script.replace("= 'system';", f"= '{domain}';").replace('my $privileged = 0;', f'my $privileged = {uid};')
    script = script.replace("eq '/Library'", f"ne '{base}'")
    script = script[:script.index('sub service_uid')] + 'sub service_uid { return $> }\n' + script[script.index('sub job'):]
    script = script[:script.index('sub busy')] + 'sub busy { return 0 }\n' + script[script.index('sub listeners'):]
    archive = io.BytesIO()
    with tarfile.open(fileobj=archive, mode='w') as package:
        for name, body in [('app', exe), ('.sha256', (hashlib.sha256(exe).hexdigest()+'  app\n').encode())]:
            file = tarfile.TarInfo(name)
            file.size = len(body)
            file.mode = 0o644
            package.addfile(file, io.BytesIO(body))
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        port = sock.getsockname()[1]
    units = ['com.apteva.native.test.'+secrets.token_hex(12) for _ in range(2)]

    def run(gen, action, reject=False):
        root = base / 'releases' / str(gen)
        meta = dict(base=str(base), root=str(root), action=action, unit=units[gen-1], user=getpass.getuser(),
                    owner=str(gen), exe='app', control=port, ports=[dict(start=port, end=port, protocol='tcp')], cursor='', limit=100)
        env = dict(APTEVA_INSTALL_ID='111', APTEVA_PROJECT_ID='fixture', APTEVA_APP_TOKEN=token,
                   APTEVA_OUTBOUND_TOKEN=token, APTEVA_APP_CONFIG='{}', APTEVA_RUNTIME_MODE='standby',
                   APTEVA_APP_PORT=str(port), APTEVA_BIND_HOST='127.0.0.1', APTEVA_DATA_DIR=str(base/'data'),
                   APTEVA_GATEWAY_URL='http://127.0.0.1:1', APTEVA_DEPLOYMENT_ID=f'deploy-{gen}',
                   APTEVA_DEPLOYMENT_GENERATION=str(gen))
        data = archive.getvalue() if action == 'prepare' else json.dumps(dict(env=env, launcher=(here/'mac-launch.pl').read_text())).encode()
        proc = subprocess.run(['/usr/bin/perl', '-e', script, '--', json.dumps(meta)], input=data,
                              capture_output=True, timeout=25, env=dict(PATH='/usr/bin:/bin:/usr/sbin:/sbin', LC_ALL='C'))
        assert (proc.returncode != 0) == reject, (action, gen, proc.returncode, proc.stderr.decode().replace(token, '***'))
        if action == 'start' and not reject:
            assert token not in (root/'.job.plist').read_text()
        assert token.encode() not in proc.stdout
        return json.loads(proc.stdout or '{}')

    def request(gen, operation, authorized=True):
        conn = http.client.HTTPConnection('127.0.0.1', port, timeout=5)
        body = json.dumps(dict(deployment_id=f'deploy-{gen}', generation=gen)) if operation != 'status' else None
        headers = {'Authorization': 'Bearer '+token, 'Content-Type': 'application/json'} if authorized else {}
        conn.request('POST' if body else 'GET', '/_apteva/runtime/app/'+operation, body, headers)
        res = conn.getresponse()
        data = res.read()
        conn.close()
        if not authorized:
            assert res.status in (401, 403), res.status
            return
        assert res.status == 200, (operation, res.status)
        if not body:
            return json.loads(data)['admitting']

    try:
        run(1, 'prepare')
        sentinel = base/'data'/'retained'
        sentinel.write_text('saved')
        for gen in (1, 2):
            assert run(gen, 'inspect')['state'] == 'prepared'
            run(gen, 'start')
            run(gen, 'start')
            for _ in range(30):
                time.sleep(.3)
                obs = run(gen, 'inspect')
                if obs['state'] == 'running':
                    break
            assert obs['state'] == 'running', (obs, run(gen, 'logs'))
            assert int(obs['process_resources']['rss_bytes']) > 0
            request(gen, 'status', False)
            assert not request(gen, 'status')
            request(gen, 'activate')
            assert request(gen, 'status')
            if gen == 1:
                run(2, 'prepare')
                run(2, 'start', reject=True)
            else:
                run(1, 'delete')
                assert request(2, 'status')
            run(gen, 'delete', reject=True)
            request(gen, 'drain')
            assert not request(gen, 'status')
            # Exercise log reads even for a quiet executor.
            with (base/'releases'/str(gen)/'.log').open('ab') as log:
                log.write(b'\nfixture log marker\n')
            assert 'fixture log marker' in run(gen, 'logs')['lines']
            if gen == 2:
                subprocess.run(['/bin/launchctl', 'kill', 'SIGTERM', domain+'/'+units[gen-1]], check=True)
                for _ in range(25):
                    time.sleep(.2)
                    obs = run(gen, 'inspect')
                    if obs['state'] == 'exited':
                        break
                assert obs['state'] == 'exited', obs
            run(gen, 'stop')
            assert run(gen, 'inspect')['state'] == 'stopped'
            assert not (base/'releases'/str(gen)/'.environment').exists()
            print('Passed lifecycle for generation', gen)
        run(2, 'delete')
        assert sentinel.read_text() == 'saved'
    finally:
        for unit in units:
            subprocess.run(['/bin/launchctl', 'bootout', domain+'/'+unit], capture_output=True)
