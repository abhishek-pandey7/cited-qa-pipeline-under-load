# Fix 5: empty table cells keep their column

Baseline: `data/index/fix4`. Only table reconstruction changed (`table_rows`, the new `column_model`, and passing their diagnostics into the table's `extra.columns`).

## Root cause

`table_rows` (1) clusters words into rows by vertical centre, then (2) splits each row at wide gaps, separately for every row, and emits the cells in order. Where each cell sat horizontally is thrown away. Attention Table 2, with each cell's x-range:

```text
y118 cells=4  [289-319] EN-DE  [331-359] EN-FR  [387-417] EN-DE  [440-469] EN-FR      <- header
y129 cells=2  [137-189] ByteNet [18]  [292-315] 23.75
y141 cells=3  [137-235] Deep-Att + PosUnk [39]  [336-354] 39.2  [435-473] 1.0 · 1020
y224 cells=4  [137-240] Transformer (base model)  [295-312] 27.3  [336-354] 38.1  [407-451] 3.3 · 1018
```

`39.2` sits under EN-FR (331-359), but with no EN-DE value before it, it is emitted second, the same position as ByteNet's EN-DE `23.75`. Nothing compares a cell's position with the header's.

## Fix

- **Columns come from the header.** The header is every row above the first row containing a numeric cell. A leaf column is a header cell that overlaps fewer than two cells of every other header row:
  - `BLEU` over `EN-DE`/`EN-FR` spans columns, so it isn't one;
  - `#FLOPs matched to GPT-3 Large`, a group label under the header, also spans columns;
  - leaf cells that overlap each other (labels stacked on two lines) merge into one column.
- **Unlabelled columns are added.** Data cells wholly left or right of every header column, such as Moshi's model names, become columns of their own.
- **Data can split a column.** If a column's data cells form two or more separate clusters, each seen in at least two rows, the column is split. This handles two sub-tables under one title. A cell that bridges the clusters merges them, so `Model / Architecture` stays one column.
- **Cells go where their centre falls.** Each gap-split cell lands in the column slot that holds its centre, so a missing value leaves an empty cell.

`extra.columns` records `aligned`, `cols`, `collisions` (two cells in one slot, which are joined) and `spanning` (a cell overlapping two columns, e.g. a merged cell).

Two attempts failed before this version:
1. Testing whether a header cell contains the centres of the cells below it missed `BLEU`, which is narrower than the two columns it heads. That merged both BLEU columns into one (`24.6 39.92`).
2. Group-label rows taken as header rows merged Dynamic Chunking Table 2's first three columns, and Moshi Table 1's, causing about 20 collisions each.

## Every table: rows whose cell count differs from the header

The same header column count is used for the before and after version of each table.

| | Before | After |
|---|---|---|
| Tables with any row ≠ header | 24 of 32 | 0 of 32 |

The after figure is guaranteed by construction: aligned rows are padded to the header's column count, so it says nothing by itself. The real remaining signal is collisions and spanning cells:

| table | header cols | aligned | rows | before: rows ≠ header | after: rows ≠ header | collisions | spanning |
|---|---|---|---|---|---|---|---|
| 1706.03762v7 Table 1 | 4 | True | 6 | 1 | 0 | 0 | 0 |
| 1706.03762v7 Table 2 | 5 | True | 13 | 8 | 0 | 0 | 4 |
| 1706.03762v7 Table 3 | 13 | True | 25 | 24 | 0 | 0 | 1 |
| 1706.03762v7 Table 4 | 3 | True | 13 | 0 | 0 | 0 | 0 |
| 2410.00037v1 Table 1 | 6 | True | 27 | 18 | 0 | 0 | 5 |
| 2410.00037v1 Table 10 | 4 | True | 8 | 1 | 0 | 0 | 0 |
| 2410.00037v1 Table 11 | 4 | True | 9 | 8 | 0 | 14 | 2 |
| 2410.00037v1 Table 12 | 6 | True | 9 | 5 | 0 | 0 | 0 |
| 2410.00037v1 Table 13 | 6 | True | 15 | 15 | 0 | 0 | 0 |
| 2410.00037v1 Table 14 | 6 | True | 3 | 0 | 0 | 0 | 0 |
| 2410.00037v1 Table 15 | 5 | True | 7 | 7 | 0 | 0 | 2 |
| 2410.00037v1 Table 16 | 12 | True | 16 | 16 | 0 | 0 | 0 |
| 2410.00037v1 Table 17 | 8 | True | 15 | 13 | 0 | 0 | 0 |
| 2410.00037v1 Table 18 | 12 | True | 34 | 0 | 0 | 0 | 0 |
| 2410.00037v1 Table 19 | 4 | True | 23 | 0 | 0 | 0 | 0 |
| 2410.00037v1 Table 2 | 11 | True | 8 | 1 | 0 | 0 | 0 |
| 2410.00037v1 Table 3 | 9 | True | 8 | 6 | 0 | 0 | 0 |
| 2410.00037v1 Table 4 | 9 | True | 9 | 4 | 0 | 0 | 0 |
| 2410.00037v1 Table 5 | 3 | True | 5 | 2 | 0 | 0 | 0 |
| 2410.00037v1 Table 6 | 6 | True | 8 | 5 | 0 | 0 | 0 |
| 2410.00037v1 Table 7 | 6 | True | 18 | 4 | 0 | 0 | 3 |
| 2410.00037v1 Table 8 | 4 | True | 9 | 0 | 0 | 0 | 0 |
| 2410.00037v1 Table 9 | 8 | True | 8 | 0 | 0 | 0 | 0 |
| 2410.00037v1 Table uncaptioned p36 | 12 | True | 2 | 0 | 0 | 0 | 0 |
| 2507.07955v2 Table 1 | 8 | True | 17 | 12 | 0 | 0 | 2 |
| 2507.07955v2 Table 2 | 12 | True | 19 | 14 | 0 | 0 | 2 |
| 2507.07955v2 Table 3 | 9 | True | 19 | 15 | 0 | 0 | 2 |
| 2507.07955v2 Table 4 | 8 | True | 5 | 2 | 0 | 0 | 0 |
| 2507.07955v2 Table 5 | 3 | True | 5 | 2 | 0 | 2 | 0 |
| 2507.07955v2 Table 6 | 5 | True | 25 | 22 | 0 | 0 | 0 |
| 2507.07955v2 Table 7 | 4 | True | 6 | 0 | 0 | 0 | 0 |
| 2507.07955v2 Table 8 | 10 | True | 4 | 1 | 0 | 0 | 0 |

- **Collisions left:**
  - **Moshi Table 11 (14 collisions):** two sub-tables side by side, with numbers (`256`, `32`) as column headers. The BF16 row's value sits centred between them and bridges the two clusters, so `256 32` and `48.8 48.5` stay joined in one cell.
  - **Dynamic Chunking Table 5 (2 collisions):** these are correct. `Transformer` and `( T9 )` both belong under "Model / Architecture".
- **Spanning cells:** these are mostly group headers and labels, which is expected. Attention Table 2's two merged cost cells (3.3·10^18 for the base model and 2.3·10^19 for the big one) span both cost columns. They land in EN-FR by their centre, which is wrong for EN-DE.

Audit (unchanged detectors): flagged chunks 90/317 → 83/319, `table_ragged` 14 → 0, `table_no_columns` 1 → 0.

## Attention Table 2

Header column count: 5. Column diagnostics after: `{'aligned': True, 'cols': 5, 'collisions': 0, 'spanning': 4}`

**Before (fix 4)**, verbatim (caption line omitted); cells per row vs header 5:

```text
[2 ≠] BLEU | Training Cost (FLOPs)
[1 ≠] Model
[4 ≠] EN-DE | EN-FR | EN-DE | EN-FR
[2 ≠] ByteNet [18] | 23.75
[3 ≠] Deep-Att + PosUnk [39] | 39.2 | 1.0 · 1020
[5] GNMT + RL [38] | 24.6 | 39.92 | 2.3 · 1019 | 1.4 · 1020
[5] ConvS2S [9] | 25.16 | 40.46 | 9.6 · 1018 | 1.5 · 1020
[5] MoE [32] | 26.03 | 40.56 | 2.0 · 1019 | 1.2 · 1020
[3 ≠] Deep-Att + PosUnk Ensemble [39] | 40.4 | 8.0 · 1020
[5] GNMT + RL Ensemble [38] | 26.30 | 41.16 | 1.8 · 1020 | 1.1 · 1021
[5] ConvS2S Ensemble [9] | 26.36 | 41.29 | 7.7 · 1019 | 1.2 · 1021
[4 ≠] Transformer (base model) | 27.3 | 38.1 | 3.3 · 1018
[4 ≠] Transformer (big) | 28.4 | 41.8 | 2.3 · 1019
```

**After**, verbatim (caption line omitted); cells per row vs header 5:

```text
[5]  | BLEU |  |  | Training Cost (FLOPs)
[5] Model |  |  |  | 
[5]  | EN-DE | EN-FR | EN-DE | EN-FR
[5] ByteNet [18] | 23.75 |  |  | 
[5] Deep-Att + PosUnk [39] |  | 39.2 |  | 1.0 · 1020
[5] GNMT + RL [38] | 24.6 | 39.92 | 2.3 · 1019 | 1.4 · 1020
[5] ConvS2S [9] | 25.16 | 40.46 | 9.6 · 1018 | 1.5 · 1020
[5] MoE [32] | 26.03 | 40.56 | 2.0 · 1019 | 1.2 · 1020
[5] Deep-Att + PosUnk Ensemble [39] |  | 40.4 |  | 8.0 · 1020
[5] GNMT + RL Ensemble [38] | 26.30 | 41.16 | 1.8 · 1020 | 1.1 · 1021
[5] ConvS2S Ensemble [9] | 26.36 | 41.29 | 7.7 · 1019 | 1.2 · 1021
[5] Transformer (base model) | 27.3 | 38.1 |  | 3.3 · 1018
[5] Transformer (big) | 28.4 | 41.8 |  | 2.3 · 1019
```

## Attention Table 3

Header column count: 13. Column diagnostics after: `{'aligned': True, 'cols': 13, 'collisions': 0, 'spanning': 1}`

**Before (fix 4)**, verbatim (caption line omitted); cells per row vs header 13:

```text
[4 ≠] train | PPL | BLEU | params
[12 ≠] N | dmodel | dff | h | dk | dv | Pdrop | ϵls | steps | (dev) | (dev) | ×106
[13] base | 6 | 512 | 2048 | 8 | 64 | 64 | 0.1 | 0.1 | 100K | 4.92 | 25.8 | 65
[5 ≠] 1 | 512 | 512 | 5.29 | 24.9
[5 ≠] 4 | 128 | 128 | 5.00 | 25.5
[1 ≠] (A)
[5 ≠] 16 | 32 | 32 | 4.91 | 25.8
[5 ≠] 32 | 16 | 16 | 5.01 | 25.4
[4 ≠] 16 | 5.16 | 25.1 | 58
[1 ≠] (B)
[4 ≠] 32 | 5.01 | 25.4 | 60
[4 ≠] 2 | 6.11 | 23.7 | 36
[4 ≠] 4 | 5.19 | 25.3 | 50
[4 ≠] 8 | 4.88 | 25.5 | 80
[7 ≠] (C) | 256 | 32 | 32 | 5.75 | 24.5 | 28
[6 ≠] 1024 | 128 | 128 | 4.66 | 26.0 | 168
[4 ≠] 1024 | 5.12 | 25.4 | 53
[4 ≠] 4096 | 4.75 | 26.2 | 90
[3 ≠] 0.0 | 5.77 | 24.6
[3 ≠] 0.2 | 4.95 | 25.5
[1 ≠] (D)
[3 ≠] 0.0 | 4.67 | 25.3
[3 ≠] 0.2 | 5.47 | 25.7
[4 ≠] (E) | positional embedding instead of sinusoids | 4.92 | 25.7
[10 ≠] big | 6 | 1024 | 4096 | 16 | 0.3 | 300K | 4.33 | 26.4 | 213
```

**After**, verbatim (caption line omitted); cells per row vs header 13:

```text
[13]  |  |  |  |  |  |  |  |  | train | PPL | BLEU | params
[13]  | N | dmodel | dff | h | dk | dv | Pdrop | ϵls | steps | (dev) | (dev) | ×106
[13] base | 6 | 512 | 2048 | 8 | 64 | 64 | 0.1 | 0.1 | 100K | 4.92 | 25.8 | 65
[13]  |  |  |  | 1 | 512 | 512 |  |  |  | 5.29 | 24.9 | 
[13]  |  |  |  | 4 | 128 | 128 |  |  |  | 5.00 | 25.5 | 
[13] (A) |  |  |  |  |  |  |  |  |  |  |  | 
[13]  |  |  |  | 16 | 32 | 32 |  |  |  | 4.91 | 25.8 | 
[13]  |  |  |  | 32 | 16 | 16 |  |  |  | 5.01 | 25.4 | 
[13]  |  |  |  |  | 16 |  |  |  |  | 5.16 | 25.1 | 58
[13] (B) |  |  |  |  |  |  |  |  |  |  |  | 
[13]  |  |  |  |  | 32 |  |  |  |  | 5.01 | 25.4 | 60
[13]  | 2 |  |  |  |  |  |  |  |  | 6.11 | 23.7 | 36
[13]  | 4 |  |  |  |  |  |  |  |  | 5.19 | 25.3 | 50
[13]  | 8 |  |  |  |  |  |  |  |  | 4.88 | 25.5 | 80
[13] (C) |  | 256 |  |  | 32 | 32 |  |  |  | 5.75 | 24.5 | 28
[13]  |  | 1024 |  |  | 128 | 128 |  |  |  | 4.66 | 26.0 | 168
[13]  |  |  | 1024 |  |  |  |  |  |  | 5.12 | 25.4 | 53
[13]  |  |  | 4096 |  |  |  |  |  |  | 4.75 | 26.2 | 90
[13]  |  |  |  |  |  |  | 0.0 |  |  | 5.77 | 24.6 | 
[13]  |  |  |  |  |  |  | 0.2 |  |  | 4.95 | 25.5 | 
[13] (D) |  |  |  |  |  |  |  |  |  |  |  | 
[13]  |  |  |  |  |  |  |  | 0.0 |  | 4.67 | 25.3 | 
[13]  |  |  |  |  |  |  |  | 0.2 |  | 5.47 | 25.7 | 
[13] (E) |  |  |  |  | positional embedding instead of sinusoids |  |  |  |  | 4.92 | 25.7 | 
[13] big | 6 | 1024 | 4096 | 16 |  |  | 0.3 |  | 300K | 4.33 | 26.4 | 213
```

## Dynamic Chunking Table 5

Header column count: 3. Column diagnostics after: `{'aligned': True, 'cols': 3, 'collisions': 2, 'spanning': 0}`

**Before (fix 4)**, verbatim (caption line omitted); cells per row vs header 3:

```text
[3] Model / Architecture | Params. | Final ppl. ↓
[4 ≠] Transformer | ( T9 ) | 29M | 2.769
[4 ≠] Mamba-2 | ( M10 ) | 33M | 2.757
[3] H-Net ( M3T1 + T15 + M4 ) | 64M | 2.705
[3] H-Net ( M3T1 + M15 + M4 ) | 66M | 2.697
```

**After**, verbatim (caption line omitted); cells per row vs header 3:

```text
[3] Model / Architecture | Params. | Final ppl. ↓
[3] Transformer ( T9 ) | 29M | 2.769
[3] Mamba-2 ( M10 ) | 33M | 2.757
[3] H-Net ( M3T1 + T15 + M4 ) | 64M | 2.705
[3] H-Net ( M3T1 + M15 + M4 ) | 66M | 2.697
```

## Missing spaces (diagnosed, not fixed)

**Root cause.** `rows_from_lines` groups a block's lines into one visual row when their boxes overlap vertically by at least half the shorter line's height. A line holding a tall maths glyph gets an inflated box:
- `…holds for both choices` measures y 540.4-561.1 (21pt tall; a normal line is about 14pt);
- Attention's `…to −∞) all values in the input` measures 459.4-478.1.

Either box overlaps the next line (`of main network…` at 552.4) by more than half a line. The two lines become one row. Inside a row, a space is added only when the horizontal gap is over 1pt, but the next line starts back at the left margin (negative gap), so the last word of one line and the first word of the next are joined. Every case checked has the glued word flush with the right margin: `choicesof` (DC p17, x562), `obtainedby` (Moshi p15, x522), `inputof` (Attention p5, x504).

**Count**, using a check independent of the audit. A rare token (seen at most twice) is counted as glued if it splits into two words that each appear at least 3 times elsewhere, or if it's capitals glued to a frequent word.

| | Before | After |
|---|---|---|
| Glued tokens flagged | 184 (153 distinct) | 184 (153 distinct) |

The counts are equal because this commit doesn't touch joining. **The check's precision is low.** By reading the list, about 17 of the 153 are real glues: `QKVprojections`, `XZprojections`, `andconsequently`, `boundaryis`, `choicesof`, `detailsinclude`, `directupsampling`, `hiddenlayer`, `inputof`, `layersdecoder`, `obtainedby`, `samecomputational`, `significantlyincreasing`, `simplydefined`, `softmaxlinear`, `thequery`, `trueend`. The rest are names (`Jianpeng`) and real compounds (`overhead`, `Longformer`).
