#!/usr/bin/env python3
# Serves the V6 fixture: python3 serve.py 8099, then http://127.0.0.1:8099/p/en-filled (en|tr, filled|empty). A path is answered with the page of the variant last opened.
import http.server, os, sys, re
root = os.path.dirname(os.path.abspath(__file__))
PAGES = {'/': 'home', '/projects': 'projects', '/projects/web': 'project', '/history': 'history', '/settings': 'settings'}
class H(http.server.SimpleHTTPRequestHandler):
    def __init__(self, *a, **k): super().__init__(*a, directory=root, **k)
    def variant(self):
        for part in (self.headers.get('Cookie') or '').split(';'):
            k, _, v = part.strip().partition('=')
            if k == 'v' and v.replace('-', '').isalnum(): return v
        return 'en-filled'
    def send_page(self, name, v, code=200):
        try: data = open(os.path.join(root, 'pages', name + '-' + v + '.html'), 'rb').read()
        except OSError:
            self.send_error(404); return
        self.send_response(code); self.send_header('Content-Type', 'text/html; charset=utf-8'); self.send_header('Content-Length', str(len(data))); self.send_header('Cache-Control', 'no-store')
        self.send_header('Set-Cookie', 'v=' + v + '; Path=/')
        self.end_headers(); self.wfile.write(data)
    def do_GET(self):
        p = self.path.split('?')[0]
        if p.startswith('/p/'):
            v = p[3:]
            if not v.replace('-', '').isalnum(): self.send_error(404); return
            return self.send_page('home', v)
        if p in PAGES:
            return self.send_page(PAGES[p], self.variant())
        if re.fullmatch(r'/projects/web/main/nobody', p):
            return self.send_page('broken', self.variant(), 404)
        if re.fullmatch(r'/projects/[^/]+/[^/]+/[^/]+', p):
            return self.send_page('agent', self.variant())
        if p == '/api/state/live':
            v = self.variant()
            try: data = open(os.path.join(root, 'live-' + v.split('-')[-1] + '.json'), 'rb').read()
            except OSError:
                self.send_error(404); return
            self.send_response(200); self.send_header('Content-Type', 'application/json'); self.send_header('Content-Length', str(len(data))); self.send_header('Cache-Control', 'no-store'); self.end_headers(); self.wfile.write(data); return
        if p.startswith('/api/') or p.startswith('/session'):
            self.send_response(404); self.end_headers(); return
        return super().do_GET()
http.server.ThreadingHTTPServer(('127.0.0.1', int(sys.argv[1]) if len(sys.argv) > 1 else 8099), H).serve_forever()
