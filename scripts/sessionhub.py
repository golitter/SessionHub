"""Manage a single Linux user installation of SessionHub on port 3220."""
import argparse
import fcntl
import http.client
import ipaddress
import json
import os
from pathlib import Path
import re
import secrets
import stat
import shutil
import socket
import sqlite3
import ssl
import subprocess
import sys
import tempfile
import time

HOME = Path.home()
BASE = HOME / '.local/share/sessionhub/3220'
CONFIG = HOME / '.config/sessionhub'
ROOT = Path(__file__).resolve().parents[1]
AGENTS = ('codex', 'dsh')
MAIN = 'sessionhub-3220.service'
PREVIEW = 'sessionhub-unified-3220.service'
CHILDREN = [f'sessionhub-3220-{a}.service' for a in AGENTS]
CERT = 'SessionHub-preview.crt'


def settings():
    cfg = json.loads((BASE / 'settings.json').read_text())
    ipaddress.IPv4Address(cfg['host'])
    return cfg


def command(*args):
    subprocess.run(args, check=True)


def systemctl(*args):
    command('systemctl', '--user', *args)


def private_bytes(path):
    info = path.lstat()
    if not stat.S_ISREG(info.st_mode) or info.st_mode & 0o077 or info.st_uid != os.getuid():
        raise PermissionError(path)
    with path.open('rb') as stream:
        if not os.path.samestat(info, os.fstat(stream.fileno())):
            raise PermissionError(path)
        return stream.read()


def secret(path):
    value = private_bytes(path).decode().strip()
    if not value:
        raise ValueError(f'empty file {path}')
    return value


def proxy_id(source):
    proxies = json.loads((source / 'proxies.json').read_text())['proxies']
    proxy = proxies[0]['proxyId']
    if sorted((r['proxyId'], r['agent'], r['tokenEnv']) for r in proxies) != [
            (proxy, a, f'PREVIEW_{a.upper()}_KEY') for a in AGENTS]:
        raise ValueError('expected a Codex and DSH preview pair')
    return proxy


def preflight(release):
    # Shared credentials cannot be repaired by switching releases.
    mail = private_bytes(CONFIG / '3220-mail.key')
    if not re.fullmatch(rb'SHK-[0-9a-f]{64}\r?\n?', mail):
        raise ValueError('invalid 3220-mail.key')
    tokens = [secret(BASE / name) for name in ('SessionHub-token.txt', 'codex.key', 'dsh.key')]
    if any(not re.fullmatch(r'[!-~]{32,}', t) for t in tokens) or len(set(tokens + [mail.decode().strip()])) != 4:
        raise ValueError('invalid or duplicate credentials')
    cfg = settings()
    if proxy_id(BASE) != cfg['proxyId'] or not Path(cfg['project']).is_dir():
        raise ValueError('invalid proxy or project configuration')
    for program in (release / 'sessionhub', release / 'sessionhub-server', Path(cfg['dsh'])):
        if not program.is_file() or not os.access(program, os.X_OK):
            raise PermissionError(program)
    ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER).load_cert_chain(
        release / CERT, BASE / 'server.key', password='')
    command('openssl', 'verify', '-CAfile', release / 'trusted.pem',
            '-verify_ip', cfg['host'], release / CERT)


def run(role):
    cfg = settings()
    address = cfg['host'] + ':3220'
    release = Path(__file__).resolve().parent
    os.chdir(cfg['project'])
    env = os.environ
    env['PATH'] = f"{HOME}/.local/bin:{cfg['nodeBin']}:/usr/local/bin:/usr/bin:/bin"
    for key in ('SESSIONHUB_PROXY_TOKEN', 'PREVIEW_CODEX_KEY', 'PREVIEW_DSH_KEY'):
        env.pop(key, None)
    if role == 'server':
        env['SESSIONHUB_MAIL_CONFIG'] = str(CONFIG / 'startup-mail.json')
        env['SESSIONHUB_TOKEN'] = secret(BASE / 'SessionHub-token.txt')
        for agent in AGENTS:
            env[f'PREVIEW_{agent.upper()}_KEY'] = secret(BASE / f'{agent}.key')
        args = [release / 'sessionhub-server', '-config', BASE / 'proxies.json',
                '-listen', address, '-tls-cert', release / CERT, '-tls-key', BASE / 'server.key',
                '-mail-key-file', CONFIG / '3220-mail.key']
        # Wait for the LAN address before counting an automatic mail attempt.
        with socket.socket() as sock:
            sock.bind((cfg['host'], 0))
        stamp = Path(env['XDG_RUNTIME_DIR']) / 'sessionhub-3220-mail'
        if not stamp.exists() or time.time() - stamp.stat().st_mtime >= 300:
            args.append('-startup-mail')
            stamp.touch()
    else:
        env['SESSIONHUB_MAIL_CONFIG'] = 'off'
        env['SESSIONHUB_TOKEN'] = secrets.token_hex(32)
        env['SESSIONHUB_PROXY_TOKEN'] = secret(BASE / f'{role}.key')
        env['SSL_CERT_FILE'] = str(release / 'trusted.pem')
        if role == 'dsh':
            env['PATH'] = str(Path(cfg['dsh']).parent) + ':' + env['PATH']
            flags = ['-dsh', cfg['dsh']]
        else:
            flags = ['-codex-socket', HOME / '.codex/app-server-control/app-server-control.sock']
        args = [release / 'sessionhub', 'serve', '-agent', role, *flags,
                '-project', cfg['project'], '-listen', '127.0.0.1:0',
                '-server', 'wss://' + address, '-proxy-id', cfg['proxyId']]
    os.execv(args[0], args)


def initialize(source, host, dsh):
    """Import the two-agent preview without executing its launcher."""
    if source.is_symlink() or not source.is_dir() or source.stat().st_uid != os.getuid() or source.stat().st_mode & 0o077:
        raise PermissionError(source)
    for path in [CONFIG / '3220-mail.key', CONFIG / 'startup-mail.json',
                 *(source / f for f in ('SessionHub-token.txt', 'codex.key', 'dsh.key', 'server.key'))]:
        secret(path)
    proxy = proxy_id(source)
    if not dsh.is_file() or not os.access(dsh, os.X_OK) or not shutil.which('node'):
        raise RuntimeError('check DSH and Node paths')
    cfg = dict(host=str(ipaddress.IPv4Address(host)), project=str(ROOT), proxyId=proxy,
               nodeBin=str(Path(shutil.which('node')).parent), dsh=str(dsh.absolute()))
    BASE.mkdir(parents=True, exist_ok=False)
    try:
        original = BASE / 'releases/preview'
        original.mkdir(parents=True)
        for file in ('SessionHub-token.txt', 'codex.key', 'dsh.key', 'server.key', 'proxies.json'):
            shutil.copyfile(source / file, BASE / file)
        for file in (CERT, 'trusted.pem', 'sessionhub', 'sessionhub-server'):
            shutil.copy(source / file, original / file)
        shutil.copyfile(__file__, original / 'sessionhub.py')
        (BASE / 'settings.json').write_text(json.dumps(cfg))
        db = sqlite3.connect((source / 'sessionhub.db').absolute().as_uri() + '?mode=ro', uri=True)
        dest = sqlite3.connect(BASE / 'sessionhub.db')
        try:
            db.backup(dest)
            if dest.execute('PRAGMA integrity_check').fetchone() != ('ok',):
                raise RuntimeError('database integrity check failed')
        finally:
            db.close()
            dest.close()
        preflight(original)
        link('current', original)
        check()
    except BaseException:
        shutil.rmtree(BASE)
        raise


def install():
    directory = HOME / '.config/systemd/user'
    directory.mkdir(parents=True, exist_ok=True)
    for name, role in zip([MAIN, *CHILDREN], ('server', *AGENTS)):
        deps = 'Wants=' + ' '.join(CHILDREN) if role == 'server' else f'PartOf={MAIN}\nAfter={MAIN}'
        unit = f"""[Unit]
Description=SessionHub 3220 {role}
StartLimitIntervalSec=0
{deps}

[Service]
UMask=0077
ExecStart=/usr/bin/python3 -B %h/.local/share/sessionhub/3220/current/sessionhub.py run {role}
Restart=always
RestartSec=5
"""
        if role == 'server':
            unit += '\n[Install]\nWantedBy=default.target\n'
        path = directory / name
        if path.is_symlink() or (path.exists() and path.read_text() != unit):
            raise RuntimeError(f'conflicting unit {path}')
        if not path.exists():
            with path.open('x') as stream:
                stream.write(unit)
    command('systemd-analyze', '--user', 'verify', *(directory / n for n in [MAIN, *CHILDREN]))
    systemctl('daemon-reload')
    systemctl('enable', MAIN)


def ready(rows, proxy):
    return {r['agent'] for r in rows if r['proxyId'] == proxy and r['online']
            and not r.get('error')} == set(AGENTS)


def check_web(conn):
    conn.request('GET', '/')
    resp = conn.getresponse()
    entry = re.search(rb'<script\b[^>]*\bsrc="(/web/assets/[\w.-]+\.js)"', resp.read())
    if resp.status != 200 or not entry:
        raise RuntimeError('web app not built')
    conn.request('GET', entry[1].decode('ascii'))
    resp = conn.getresponse()
    if resp.status != 200 or 'javascript' not in resp.getheader('Content-Type', '') or not resp.read():
        raise RuntimeError('web entry unavailable')


def check():
    cfg = settings()
    ctx = ssl.create_default_context(cafile=BASE / 'current' / CERT)
    conn = http.client.HTTPSConnection(cfg['host'], 3220, timeout=5, context=ctx)
    try:
        check_web(conn)
        token = secret(BASE / 'SessionHub-token.txt')
        conn.request('GET', '/api/v1/projects', headers={'Authorization': 'Bearer ' + token})
        resp = conn.getresponse()
        if resp.status != 200 or not ready(json.load(resp)['proxies'], cfg['proxyId']):
            raise RuntimeError('project API or agents unavailable')
    finally:
        conn.close()
    print(f"https://{cfg['host']}:3220/  HTTPS OK  Codex OK  DSH OK")


def check_units():
    # A single systemctl is-active query succeeds if ANY named unit is active.
    for unit in (MAIN, *CHILDREN):
        systemctl('is-active', '--quiet', unit)


def restart():
    systemctl('restart', MAIN)
    # DSH may need two 30-second startup attempts plus the systemd delay.
    deadline = time.monotonic() + 75
    while True:
        try:
            check_units()
            check()
            return
        except (subprocess.CalledProcessError, OSError, http.client.HTTPException, RuntimeError, ValueError, KeyError):
            if time.monotonic() >= deadline:
                raise
            time.sleep(1)


def link(name, target):
    tmp = BASE / (name + '.next')
    tmp.unlink(missing_ok=True)
    tmp.symlink_to(target)
    tmp.replace(BASE / name)


def activate(release, replace_preview=False):
    old = (BASE / 'current').resolve(strict=True)
    # Reserve the recovery link before stopping anything, even on a full disk.
    recovery = BASE / 'recovery'
    link('recovery', old)
    link('current', release)
    try:
        if replace_preview:
            systemctl('stop', PREVIEW)
        restart()
        recovery.replace(BASE / 'previous')
    except BaseException:
        print('切换失败，正在恢复旧版本', file=sys.stderr)
        recovery.replace(BASE / 'current')
        if not replace_preview or subprocess.call(
                ['systemctl', '--user', 'is-active', '--quiet', PREVIEW]) != 0:
            restart()
        raise


def certificate(release):
    path = release / CERT
    command('openssl', 'x509', '-in', path, '-noout', '-enddate', '-checkend', '0')
    if subprocess.call(['openssl', 'x509', '-in', path, '-noout', '-checkend', '1209600'],
                       stdout=subprocess.DEVNULL):
        print('证书将在 14 天内过期，请安排续签', file=sys.stderr)


def build(renew):
    release = Path(tempfile.mkdtemp(prefix=time.strftime('%Y%m%d-%H%M%S-'), dir=BASE / 'releases'))
    try:
        os.chdir(ROOT)
        if renew:
            command('openssl', 'req', '-new', '-x509', '-days', '365', '-key', BASE / 'server.key',
                    '-subj', '/CN=SessionHub', '-addext', 'subjectAltName=IP:' + settings()['host'],
                    '-out', release / CERT)
            (release / 'trusted.pem').write_bytes(
                Path(ssl.get_default_verify_paths().cafile or '/etc/ssl/certs/ca-certificates.crt').read_bytes() +
                b'\n' + (release / CERT).read_bytes())
        else:
            for file in (CERT, 'trusted.pem'):
                shutil.copyfile(BASE / 'current' / file, release / file)
        certificate(release)
        command('pnpm', '--dir', 'web', 'build')
        for name, folder in [('sessionhub-server', 'server'), ('sessionhub', 'local-proxy')]:
            command('go', 'build', '-o', release / name, f'./{folder}/cmd/{name}')
        shutil.copyfile(__file__, release / 'sessionhub.py')
        return release
    except BaseException:
        shutil.rmtree(release)
        raise


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser()
    actions = parser.add_subparsers(dest='action', required=True)
    actions.add_parser('run').add_argument('role', choices=['server', *AGENTS])
    init = actions.add_parser('import-preview')
    init.add_argument('source', type=Path)
    init.add_argument('host')
    init.add_argument('dsh', type=Path)
    deploy = actions.add_parser('deploy')
    deploy.add_argument('--renew-cert', action='store_true')
    deploy.add_argument('--replace-preview', action='store_true')
    for action in ('status', 'install', 'restart', 'rollback'):
        actions.add_parser(action)
    args = parser.parse_args()
    if args.action == 'import-preview':
        initialize(args.source, args.host, args.dsh)
        return
    if args.action == 'run':
        run(args.role)
        return
    with (BASE / 'deploy.lock').open('a') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        current = (BASE / 'current').resolve(strict=True)
        if args.action == 'install':
            install()
            return
        if args.action == 'status':
            print('current', current.name)
            command('loginctl', 'show-user', str(os.getuid()), '-p', 'Linger')
            systemctl('is-enabled', MAIN)
            check_units()
            certificate(current)
            check()
            return
        release = current
        if args.action == 'rollback':
            release = (BASE / 'previous').resolve(strict=True)
        if args.action == 'deploy':
            if args.replace_preview:
                if current.name != 'preview':
                    raise RuntimeError('preview already replaced')
                systemctl('is-enabled', MAIN)
                systemctl('is-active', PREVIEW)
            release = build(args.renew_cert)
            if args.replace_preview:
                check()
        else:
            certificate(release)
        preflight(release)
        (Path(os.environ['XDG_RUNTIME_DIR']) / 'sessionhub-3220-mail').unlink(missing_ok=True)
        if release == current:
            restart()
        else:
            activate(release, args.action == 'deploy' and args.replace_preview)
        print('current', release.name)


if __name__ == '__main__':
    main()
