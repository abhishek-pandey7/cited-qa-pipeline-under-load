Baseline is `data/index/v1` (the run reviewed in `docs/parse-review.md`). `audit.py` is unchanged, so the flag counts are comparable.

## What changed

- **Rows know their cells.** Each row's cells are counted from word positions; a gap wider than the font size splits two cells. Table rows have 3-12 cells and prose rows have 1. This works whether or not a caption is found.
- **Prose excludes table-shaped blocks.** In v1, blocks of table rows counted as prose (wide, many words), so table regions stopped at them and figure regions walked past them.
- **Table walk.** It takes table-shaped blocks plus blocks of short rows (headers, group labels, columns of names), stops at prose or a gap over 25pt, and trims trailing short-row blocks. A short-row block must be within 12pt of the table. It goes in whichever direction from the caption has more table rows, and stops at any block another float has already claimed.
- **Order.** Table captions go before figure captions, and narrow (side-by-side) table captions before full-width ones. A narrow caption only claims blocks within its own width.
- **Not caption-only.** Unclaimed runs of table-shaped blocks become tables even with no caption: at least 3 table rows (or 2 rows of 5+ cells), mostly numeric, little maths, and not mostly single letters. A run is attached to a caption-less "Table N" within 80pt if there is one.
- **Footnotes need a marker** (`4To…`, `∗Equal…`). Small-font tables at the foot of a page were being taken for footnotes.
- **Tables are emitted in reading order.** In v1, a page's tables were emitted before its other elements, so a table below a heading got the previous section. This bug predates the fix. It's fixed here because it mislabelled most of the newly recovered tables.

## Attempts that broke things, before this version

1. Making figure walks stop at table-shaped blocks left most figure text undropped. Figure labels spread across a row look like table rows, so 220 lines of Moshi figure text went to body and equations, equation fragments rose from 1 to 9, and 37 v1 chunks had their sentences split. Reverted: figure walks claim anything that isn't prose, and tables are protected by being claimed first.
2. Rejecting maths-heavy blocks emptied Attention Table 1 (Big-O cells are set in maths fonts).
3. Requiring 30% numbers in two-cell rows truncated Moshi Table 1 (`Number of heads 32`).
4. Allowing only one short block before a table row cut Dynamic Chunking Table 6 in half (it has blocks that are a column of names).
5. Letting short blocks chain at 25pt made Table 4 walk through Figure 6's labels into Table 5's rows on p17.
6. A bug in the walk: the running edge took each block's own bottom, not the maximum so far, so a tall block beside short ones made the next row look too far away.
7. The caption-less detector turned Figure 4's byte visualisation into a "table" (`77 69 74 68 … / w i t h | k e y`). It now rejects runs that are mostly single letters, so that text is back in body as it was in v1.

## Still wrong after this fix (not in scope)

- **Empty cells are still dropped when rows are rebuilt,** so values in sparse tables shift columns (Attention Tables 2 and 3). `table_ragged` stays at 14 because many of the newly recovered tables are sparse.
- **Moshi Table 18 (ALERT) is split into 6 row-chunks** because it is more than twice the piece size. Each part repeats the caption and header.
- **Dynamic Chunking's byte visualisations (Figures 4 and 16) still leak into body text,** as in v1.
