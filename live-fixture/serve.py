#!/usr/bin/env python3
# Serves the live-map fixture: python3 serve.py 8099, then http://127.0.0.1:8099/p/en-5 (en|tr, 0|1|5|20). Static files come from this directory; /api/state/live answers the JSON of the page last opened.
import http.server, os, sys
root = os.path.dirname(os.path.abspath(__file__))
class H(http.server.SimpleHTTPRequestHandler):
    def __init__(self, *a, **k): super().__init__(*a, directory=root, **k)
    def variant(self):
        for part in (self.headers.get('Cookie') or '').split(';'):
            k, _, v = part.strip().partition('=')
            if k == 'v' and v.replace('-', '').isalnum(): return v
        return 'en-5'
    def send_file(self, path, ctype, cookie=None):
        try: data = open(os.path.join(root, path), 'rb').read()
        except OSError:
            self.send_error(404); return
        self.send_response(200); self.send_header('Content-Type', ctype); self.send_header('Content-Length', str(len(data))); self.send_header('Cache-Control', 'no-store')
        if cookie: self.send_header('Set-Cookie', 'v=' + cookie + '; Path=/')
        self.end_headers(); self.wfile.write(data)
    def do_GET(self):
        p = self.path.split('?')[0]
        if p == '/' or p.startswith('/p/'):
            v = p[3:] if p.startswith('/p/') else 'en-5'
            if not v.replace('-', '').isalnum(): self.send_error(404); return
            return self.send_file('pages/' + v + '.html', 'text/html; charset=utf-8', v)
        if p == '/api/state/live': return self.send_file('api/live-' + self.variant() + '.json', 'application/json')
        if p.startswith('/api/'):
            self.send_response(404); self.end_headers(); return
        return super().do_GET()
http.server.ThreadingHTTPServer(('127.0.0.1', int(sys.argv[1]) if len(sys.argv) > 1 else 8099), H).serve_forever()
