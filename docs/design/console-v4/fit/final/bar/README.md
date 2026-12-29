# The bottom bar at 320 px and 390 px, 100 % and 200 % text (FIX-2594, R-FIT9-D P2-1)

Chromium, light and dark. At 100 % the four places are one row of a quarter each (bar 69 px high, as before). At 200 % text they wrap into two rows (320 px: 2x2; 390 px: three and one) and no item is cut or leaves the viewport (measured: every item's left >= 0 and right <= viewport width). Rule: `.bar > nav ul { flex-wrap: wrap }`, `.bar > nav li { flex: 1 1 25%; min-width: max-content }`, pinned in `fit8Table` (`fit9_test.go`).
