#!/usr/bin/env python3
# Serves the layout fixture: python3 serve.py 8098, then http://127.0.0.1:8098/p/en-filled (en|tr, filled|empty). The links between the pages go on working: a path is answered with the page of the variant last opened.
import http.server, os, sys
root = os.path.dirname(os.path.abspath(__file__))
PAGES = {'/': 'home', '/projects': 'projects', '/projects/shop': 'project', '/projects/shop/main/kindi': 'agent', '/projects/login-keycloak/main/kindi': 'agentrich', '/history': 'history', '/settings': 'settings'}
class H(http.server.SimpleHTTPRequestHandler):
    def __init__(self, *a, **k): super().__init__(*a, directory=root, **k)
    def variant(self):
        for part in (self.headers.get('Cookie') or '').split(';'):
            k, _, v = part.strip().partition('=')
            if k == 'v' and v.replace('-', '').isalnum(): return v
        return 'en-filled'
    def send_page(self, name, v):
        try: data = open(os.path.join(root, 'pages', name + '-' + v + '.html'), 'rb').read()
        except OSError:
            self.send_error(404); return
        self.send_response(200); self.send_header('Content-Type', 'text/html; charset=utf-8'); self.send_header('Content-Length', str(len(data))); self.send_header('Cache-Control', 'no-store')
        self.send_header('Set-Cookie', 'v=' + v + '; Path=/')
        self.end_headers(); self.wfile.write(data)
    def do_GET(self):
        p = self.path.split('?')[0]
        if p.startswith('/p/'):
            v = p[3:]
            if not v.replace('-', '').isalnum(): self.send_error(404); return
            return self.send_page('home', v)
        if p in PAGES:
            name, v = PAGES[p], self.variant()
            if name == 'agentrich':
                if 'tab=changes' in self.path: name = 'agentrichchanges'
                if not os.path.exists(os.path.join(root, 'pages', name + '-' + v + '.html')): name = 'agent'
            return self.send_page(name, v)
        if p.startswith('/api/') or p.startswith('/session'):
            self.send_response(404); self.end_headers(); return
        return super().do_GET()
http.server.ThreadingHTTPServer(('127.0.0.1', int(sys.argv[1]) if len(sys.argv) > 1 else 8098), H).serve_forever()
