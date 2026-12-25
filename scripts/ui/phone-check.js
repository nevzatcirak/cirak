#!/usr/bin/env node
// Task #1616 (ADR-041 section 2.7): the headless check that the console fits a phone. It is not part of `go test` (it needs a browser); the structure it
// found necessary is pinned without one in internal/dashboard/phone_test.go.
//
//   1. serve the fixtures (fake data only, nothing real is read or contacted):
//        CIRAK_PHONE_SERVE=127.0.0.1:18616 go test -run TestPhoneServe -count=1 -timeout 1h ./internal/dashboard/
//   2. in another shell, with playwright-core and a headless Chromium installed (npm install playwright-core; npx playwright-core install chromium-headless-shell):
//        node scripts/ui/phone-check.js [widths=390,320] [screenshot-dir] [v]
//        BASE=http://127.0.0.1:18616 SESSION=<claude session id of the fixture, see phone_serve_test.go> node scripts/ui/phone-check.js
//
// For every page at every width it prints one line: scrollWidth against clientWidth of the document, the height of the header, and the number of controls
// smaller than 44 px (a control with a ::after hit area counts with it). With `v` it also lists the elements whose box sticks out of the screen without
// sitting inside a box that scrolls (this finds what `overflow-x: clip` on the page hides from scrollWidth) and the small controls. Exit code 1 when a page
// overflows, an element sticks out, a control is under 44 px, or the header is not 49 px (48 px and its border) or less.
const { chromium } = require('playwright-core');

const BASE = process.env.BASE || 'http://127.0.0.1:18616';
const U = process.env.SESSION || '716f2b8a-1c3d-4e5f-8a9b-0c1d2e3f4a5b';
const pages = ['/', '/sessions', '/sessions?archived=1', '/executions', '/catalog', '/audit', '/health', '/profiles', '/profiles/default', '/workspaces', '/workspaces/ws_aaaaaaaaaaaaaaaaaaaaaaaaaa', '/workspaces/ws_cccccccccccccccccccccccccc', '/workers/add',
  '/workers/b/extensions', '/session/claudecode/' + U, '/session/claudecode/' + U + '/transcript', '/session/opencode/ses_demo0001'];
const widths = (process.argv[2] || '390,360,320').split(',').map(Number);
const shotDir = process.argv[3] || '';
const verbose = process.argv[4] === 'v';

(async () => {
  const browser = await chromium.launch();
  let bad = 0;
  for (const w of widths) {
    const ctx = await browser.newContext({ viewport: { width: w, height: 844 }, hasTouch: true, isMobile: true, deviceScaleFactor: 1 });
    for (const p of pages) {
      const pg = await ctx.newPage();
      const r = await pg.goto(BASE + p, { waitUntil: 'load' });
      await pg.waitForTimeout(150);
      const m = await pg.evaluate(() => {
        const de = document.documentElement, vw = de.clientWidth, off = [], small = [];
        for (const e of document.querySelectorAll('body *')) {
          const rc = e.getBoundingClientRect();
          if (rc.width === 0 || e.closest('details:not([open]) > :not(summary)')) { continue; }
          if (rc.right > vw + 1) {
            let a = e.parentElement, inside = false;
            while (a && a !== document.body) {
              const o = getComputedStyle(a).overflowX;
              if ((o === 'auto' || o === 'scroll' || o === 'hidden' || o === 'clip') && a.getBoundingClientRect().right <= vw + 1) { inside = true; break; }
              a = a.parentElement;
            }
            if (!inside) { off.push(e.tagName.toLowerCase() + (e.id ? '#' + e.id : '') + (typeof e.className === 'string' && e.className ? '.' + e.className.split(' ').join('.') : '') + ' right=' + Math.round(rc.right)); }
          }
        }
        for (const e of document.querySelectorAll('a,button,summary,input,select')) {
          const rc = e.getBoundingClientRect(), cs = getComputedStyle(e), af = getComputedStyle(e, '::after');
          const h = rc.height + ((af.content && af.content !== 'none' && af.position === 'absolute') ? 24 : 0);
          if (e.classList.contains('skip') || !rc.width || cs.display === 'inline' || cs.visibility === 'hidden' || e.hidden || e.closest('.visually-hidden')) { continue; }
          if (/^(checkbox|radio|hidden)$/.test(e.type || '')) { continue; }
          if (h < 44) { small.push(e.tagName.toLowerCase() + ':' + (e.textContent || '').trim().slice(0, 18) + ' h=' + Math.round(h)); }
        }
        const bar = document.querySelector('.topbar');
        return { sw: de.scrollWidth, cw: de.clientWidth, head: bar ? Math.round(bar.getBoundingClientRect().height) : null, off, small };
      });
      const fail = r.status() !== 200 || m.sw > m.cw || m.off.length > 0 || m.small.length > 0 || m.head > 49;
      if (fail) { bad++; }
      console.log(w, p.replace(U, '<session>'), r.status(), 'scrollWidth=' + m.sw, 'clientWidth=' + m.cw, 'header=' + m.head + 'px', 'sticking-out=' + m.off.length, 'small-controls=' + m.small.length, fail ? 'FAIL' : 'ok');
      if (verbose || fail) {
        if (m.off.length) { console.log('   sticks out:', m.off.slice(0, 6).join(' | ')); }
        if (m.small.length) { console.log('   under 44 px:', m.small.slice(0, 8).join(' | ')); }
      }
      if (shotDir) { await pg.screenshot({ path: shotDir + '/' + w + '-' + p.replace(/[^a-z0-9]/gi, '_').replace(U.replace(/-/g, '_'), 'session') + '.png' }); }
      await pg.close();
    }
    await ctx.close();
  }
  await browser.close();
  console.log(bad ? bad + ' page(s) FAILED' : 'all pages fit at ' + widths.join(' and ') + ' px');
  process.exit(bad ? 1 : 0);
})().catch((e) => { console.error('ERR', e.message.slice(0, 500)); process.exit(2); });
