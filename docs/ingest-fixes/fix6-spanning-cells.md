# Fix 6: mark spanning cells

Baseline is `data/index/fix5`. A cell that overlaps two or more columns by at least 3pt each is no longer placed by its centre. It goes into the **first** column it overlaps, followed by `[spans: …]` naming every column it covers by its header label. Columns now carry labels: labels stacked on two lines are joined top to bottom; a column with no header shows as `column N`; a split column keeps its parent's label.

## Attention Table 2

Before (fix 5): the base and big training costs sat under the cost EN-FR column only.
```text
Transformer (base model) | 27.3 | 38.1 |  | 3.3 · 1018
Transformer (big) | 28.4 | 41.8 |  | 2.3 · 1019
```
After:
```text
 | BLEU [spans: EN-DE, EN-FR] |  | Training Cost (FLOPs) [spans: EN-DE, EN-FR] | 
Transformer (base model) | 27.3 | 38.1 | 3.3 · 1018 [spans: EN-DE, EN-FR] | 
Transformer (big) | 28.4 | 41.8 | 2.3 · 1019 [spans: EN-DE, EN-FR] | 
```

## All 23 cells now marked

- **Attention:**
  - Table 2: the two group headers and the two merged costs.
  - Table 3: `positional embedding instead of sinusoids [spans: dmodel, dff, h, dk, dv, Pdrop]`.
- **Moshi:**
  - Table 1: group labels such as `Temporal Transformer`, and `3000 steps, e.g. 4 min. [spans: post-training, fisher]`.
  - Table 7: three group labels.
  - Table 11: two sub-table titles.
  - Table 15: two headers.
- **Dynamic Chunking:** Tables 1-3, the group labels `#FLOPs matched to GPT-3 Large/XL`.

## Checks

- **Non-table chunk text:** identical in order (41, 126 and 113 chunks).
- **Table cell tokens:** 0 lost. The 111 gained tokens are all `[spans: …]` annotations.

## Not right yet

- **Moshi Table 11** shows its sub-table title as both labels (`a) Moshi after single-stream pretraining [spans: a) Moshi after single-stream pretraining, a) Moshi after sing…`). Its columns were split from one column, so each half inherits that column's label, which is the title.
- **Group labels** (`#FLOPs matched to GPT-3 Large`) are marked as spanning only the columns their text happens to cover (Model, Input, Tokenizer). The row really labels the whole group below it.
