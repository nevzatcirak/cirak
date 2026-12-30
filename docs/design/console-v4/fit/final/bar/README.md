# The bottom bar at 320 px and 390 px, 100 % and 200 % text (FIX-2594, R-FIT9-D P2-1)

Chromium, light and dark. At 100 % the four places are one row of a quarter each (bar 69 px high, as before). At 200 % text they wrap into two rows (320 px: 2x2; 390 px: three and one) and no item is cut or leaves the viewport (measured: every item's left >= 0 and right <= viewport width). Rule: `.bar > nav ul { flex-wrap: wrap }`, `.bar > nav li { flex: 1 1 25%; min-width: max-content }`, pinned in `fit8Table` (`fit9_test.go`).

## The Changes footer on the bar (FIX-2594-2, R-FIT9-D2 P2-1)

The fixed Changes footer (Merge) sits at `--bar-h` above the bottom, and `--bar-h` is set by the rules that decide the bar's rows (rows x 48px + 21px): 69px from 17em wide, 117px (two rows) under 17em, 213px (one place a row) under 9.5em. The bands are in `em` of the browser's own text size, because a media query's `em` is the default font size.

`Changes-<width>-<text>-<scheme>.png` and `Home-<width>-<text>-light.png`: 320 and 390 px, 100 % and 200 % text (plus 320 px at 300 %). In each, measured in Chromium, the footer's bottom edge equals the bar's top edge, so no part of Merge is under the bar, and no place is cut.

How text size was simulated here: **by the browser's own default font size** (Chromium `--blink-settings=defaultFontSize=32`, the same thing as the text-size setting, so `rem` and the media queries' `em` both follow it). The first set of pictures (`Bar-*.png`, FIX-2594) used `html{font-size:200%}` instead, which changes `rem` but not a media query's `em`.
