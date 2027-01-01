#!/usr/bin/env python3
# Serves the console-v5 fixture (STAND-IN, #3142): python3 serve.py 8098, then http://127.0.0.1:8098/_ to pick a case (en or tr, full or empty).
# Every page is at the address the real console gives it, so links, the sheet and the settings pane work; nothing is saved (a form answers 405).
import http.server, os, sys, urllib.parse
root = os.path.dirname(os.path.abspath(__file__))
cases = sorted(d for d in os.listdir(os.path.join(root, 'pages')))
types = {'.css': 'text/css', '.js': 'text/javascript', '.svg': 'image/svg+xml', '.woff2': 'font/woff2', '.txt': 'text/plain; charset=utf-8', '.png': 'image/png'}
class H(http.server.BaseHTTPRequestHandler):
    def case(self):
        for part in (self.headers.get('Cookie') or '').split(';'):
            k, _, v = part.strip().partition('=')
            if k == 'v' and v in cases: return v
        return None
    def send(self, code, data, ctype, extra=()):
        self.send_response(code); self.send_header('Content-Type', ctype); self.send_header('Content-Length', str(len(data))); self.send_header('Cache-Control', 'no-store')
        for k, v in extra: self.send_header(k, v)
        self.end_headers(); self.wfile.write(data)
    def chooser(self):
        li = ''.join('<li><a href="/_/%s">%s</a></li>' % (c, c) for c in cases)
        self.send(200, ('<!DOCTYPE html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>console-v5 fixture</title><body style="font:16px/1.5 system-ui;margin:2rem"><h1>console-v5 fixture</h1><p>Pick a case; /_ brings you back here.</p><ul>%s</ul></body></html>' % li).encode(), 'text/html; charset=utf-8')
    def do_POST(self): self.send(405, b'The fixture saves nothing.', 'text/plain; charset=utf-8')
    do_PUT = do_DELETE = do_PATCH = do_POST
    def do_GET(self):
        raw = self.path.split('#')[0]
        path = urllib.parse.unquote(raw.split('?')[0])
        if '..' in raw or '\\\\' in raw: return self.send(404, b'', 'text/plain')
        if path in ('/_', '/_/'): return self.chooser()
        if path.startswith('/_/') and path[3:] in cases: return self.send(303, b'', 'text/plain', [('Location', '/'), ('Set-Cookie', 'v=' + path[3:] + '; Path=/; SameSite=Lax')])
        ext = os.path.splitext(path)[1]
        if ext in types:
            f = os.path.join(root, path.lstrip('/'))
            if os.path.isfile(f): return self.send(200, open(f, 'rb').read(), types[ext])
            return self.send(404, b'', 'text/plain')
        c = self.case()
        if c is None: return self.chooser()
        key = raw if '?' in raw else path
        name = 'index.html' if key == '/' else key.lstrip('/').replace('?', '@') + '.html'
        f = os.path.join(root, 'pages', c, urllib.parse.unquote(name))
        if os.path.isfile(f):
            return self.send(200, open(f, 'rb').read(), 'application/json' if key.startswith('/api/') else 'text/html; charset=utf-8')
        if key.startswith('/api/'): return self.send(404, b'{}', 'application/json')
        self.send(404, ('<!DOCTYPE html><meta charset="utf-8"><p>The fixture has no page for %s in %s. <a href="/">Home</a> · <a href="/_">cases</a></p>' % (key.replace('<', '&lt;'), c)).encode(), 'text/html; charset=utf-8')
http.server.ThreadingHTTPServer(('127.0.0.1', int(sys.argv[1]) if len(sys.argv) > 1 else 8098), H).serve_forever()
