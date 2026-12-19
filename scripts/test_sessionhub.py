import json
import os
import sqlite3
import ssl
import tempfile
import unittest
from pathlib import Path
from unittest.mock import Mock, patch

import sessionhub as hub


class Deployment(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        change = patch.object(hub, 'BASE', root)
        change.start()
        self.addCleanup(change.stop)
        self.old, self.new = root / 'old', root / 'new'
        self.old.mkdir()
        self.new.mkdir()
        hub.link('current', self.old)

    def test_healthy_release_can_be_reverted(self):
        with patch.object(hub, 'restart'):
            hub.activate(self.new)
            self.assertEqual(hub.BASE.joinpath('previous').resolve(), self.old)
            hub.activate(hub.BASE.joinpath('previous').resolve())
            self.assertEqual(hub.BASE.joinpath('current').resolve(), self.old)
            self.assertEqual(hub.BASE.joinpath('previous').resolve(), self.new)

    def test_failure_restores_service_and_keeps_previous(self):
        hub.link('previous', self.old)
        with patch.object(hub, 'restart', side_effect=[RuntimeError(), None]) as restart:
            with self.assertRaises(RuntimeError):
                hub.activate(self.new)
            self.assertEqual(restart.call_count, 2)
        self.assertEqual(hub.BASE.joinpath('current').resolve(), self.old)
        self.assertEqual(hub.BASE.joinpath('previous').resolve(), self.old)

    def test_each_unit_must_be_active(self):
        def probe(action, *names):
            if action == 'is-active' and names == ('--quiet', hub.CHILDREN[1]):
                raise RuntimeError('DSH offline')
        with patch.object(hub, 'systemctl', side_effect=probe):
            with self.assertRaisesRegex(RuntimeError, 'DSH offline'):
                hub.check_units()

    def test_preview_stop_failure_restores_current(self):
        with patch.object(hub, 'systemctl', side_effect=RuntimeError('stop failed')), \
                patch('subprocess.call', return_value=3), patch.object(hub, 'restart') as restart:
            with self.assertRaisesRegex(RuntimeError, 'stop failed'):
                hub.activate(self.new, replace_preview=True)
            self.assertEqual((hub.BASE / 'current').resolve(), self.old)
            restart.assert_called_once()

    def test_link_failure_before_preview_stop_leaves_it_running(self):
        with patch.object(hub, 'link', side_effect=OSError('disk full')), \
                patch.object(hub, 'systemctl') as control:
            with self.assertRaises(OSError):
                hub.activate(self.new, replace_preview=True)
            control.assert_not_called()

    def test_unbuilt_or_missing_web_assets_are_unhealthy(self):
        for body in (b'<html>build instructions', b'<html><script src="/web/assets/index-X.js">'):
            conn = Mock()
            page = Mock(status=200)
            page.read.return_value = body
            conn.getresponse.side_effect = [page, Mock(status=404)]
            with self.assertRaises(RuntimeError):
                hub.check_web(conn)

    def test_invalid_shared_key_prevents_restart(self):
        with patch.dict(os.environ, XDG_RUNTIME_DIR=str(hub.BASE)), \
                patch.object(hub, 'CONFIG', hub.BASE), patch.object(hub, 'certificate'), \
                patch.object(hub, 'restart') as restart, patch('sys.argv', ['hub', 'restart']):
            key = hub.BASE / '3220-mail.key'
            key.write_text('SHK-' + 'a' * 64 + '\n\n')
            key.chmod(0o600)
            previous = os.umask(0o077)
            self.addCleanup(os.umask, previous)
            with self.assertRaisesRegex(ValueError, '3220-mail.key'):
                hub.main()
            restart.assert_not_called()

    def test_private_files_reject_symlinks_and_public_permissions(self):
        key = hub.BASE / 'key'
        key.write_text('secret')
        key.chmod(0o644)
        with self.assertRaises(PermissionError):
            hub.secret(key)
        key.chmod(0o600)
        link = hub.BASE / 'alias'
        link.symlink_to(key)
        with self.assertRaises(PermissionError):
            hub.secret(link)

    def test_auto_restart_limits_mail_but_keeps_login(self):
        cfg = dict(project='.', nodeBin='/bin', host='127.0.0.1')
        with patch.object(hub, 'settings', return_value=cfg), \
                patch.object(hub, 'secret', return_value='test'), \
                patch.dict(os.environ, XDG_RUNTIME_DIR=str(hub.BASE)), \
                patch('socket.socket'), patch('os.execv') as execute:
            hub.run('server')
            hub.run('server')
            os.utime(hub.BASE / 'sessionhub-3220-mail', (1, 1))
            hub.run('server')
            args = [call.args[1] for call in execute.call_args_list]
            self.assertEqual(['-startup-mail' in a for a in args], [True, False, True])
            self.assertTrue(all('-mail-key-file' in a for a in args))

    def test_renewal_is_staged_and_trusted(self):
        (hub.BASE / 'releases').mkdir()
        (hub.BASE / 'settings.json').write_text('{"host":"192.168.1.5"}')
        hub.command('openssl', 'genpkey', '-algorithm', 'EC', '-pkeyopt',
                    'ec_paramgen_curve:P-256', '-out', hub.BASE / 'server.key')
        original = hub.command
        self.addCleanup(os.chdir, os.getcwd())
        with patch.object(hub, 'command', side_effect=lambda *a: original(*a) if a[0] == 'openssl' else None):
            release = hub.build(True)
        ssl.create_default_context(cafile=release / 'trusted.pem')
        hub.command('openssl', 'verify', '-CAfile', release / 'trusted.pem',
                    '-verify_ip', '192.168.1.5', release / hub.CERT)
        self.assertEqual((hub.BASE / 'current').resolve(), self.old)

    def test_import_copies_sqlite_and_refuses_overwrite(self):
        source = self.old
        source.chmod(0o700)
        target = hub.BASE / 'destination'
        previous = os.umask(0o077)
        self.addCleanup(os.umask, previous)
        for name, text in [('3220-mail.key', 'SHK-' + 'a' * 64), ('startup-mail.json', '{}'),
                           ('SessionHub-token.txt', 'b' * 64), ('codex.key', 'c' * 64),
                           ('dsh.key', 'd' * 64)]:
            (source / name).write_text(text)
        for name in ('sessionhub', 'sessionhub-server', 'dsh'):
            (source / name).touch(mode=0o700)
        proxies = [dict(agent=a, proxyId='box', tokenEnv=f'PREVIEW_{a.upper()}_KEY') for a in hub.AGENTS]
        (source / 'proxies.json').write_text(json.dumps(dict(proxies=proxies)))
        with sqlite3.connect(source / 'sessionhub.db') as db:
            db.execute('CREATE TABLE example AS SELECT 42 AS value')
        db.close()
        hub.command('openssl', 'req', '-x509', '-newkey', 'ec', '-pkeyopt', 'ec_paramgen_curve:P-256',
                    '-nodes', '-keyout', source / 'server.key', '-out', source / hub.CERT,
                    '-subj', '/CN=SessionHub', '-addext', 'subjectAltName=IP:127.0.0.1')
        (source / 'trusted.pem').write_bytes((source / hub.CERT).read_bytes())
        with patch.object(hub, 'BASE', target), patch.object(hub, 'CONFIG', source), \
                patch.object(hub, 'check'), patch('shutil.which', return_value='/usr/bin/node'):
            hub.initialize(source, '127.0.0.1', source / 'dsh')
            with self.assertRaises(FileExistsError):
                hub.initialize(source, '127.0.0.1', source / 'dsh')
            with sqlite3.connect(target / 'sessionhub.db') as db:
                self.assertEqual(db.execute('SELECT value FROM example').fetchone(), (42,))
            db.close()
            (target / 'codex.key').write_text('d' * 64)
            with self.assertRaisesRegex(ValueError, 'duplicate'):
                hub.preflight(target / 'current')

    def test_offline_or_wrong_agent_is_unhealthy(self):
        rows = [dict(proxyId='test', agent=a, online=True) for a in hub.AGENTS]
        self.assertTrue(hub.ready(rows, 'test'))
        self.assertFalse(hub.ready(rows[:1], 'test'))
        rows[1]['online'] = False
        self.assertFalse(hub.ready(rows, 'test'))
        self.assertFalse(hub.ready(rows, 'other'))


if __name__ == '__main__':
    unittest.main()
