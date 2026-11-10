# Fix 5 check: lost text (fix4 -> fix5)

## Audit flags

Flagged chunks: 90 of 317 before, 83 of 319 after.

| detector | before | after |
|---|---|---|
| stray_accent | 33 | 33 |
| float_in_other_section | 28 | 28 |
| table_in_text | 10 | 10 |
| table_ragged | 14 | 0 |
| hyphen_break | 6 | 6 |
| bad_glyph | 3 | 3 |
| not_a_reference | 3 | 3 |
| math_in_text | 2 | 2 |
| fragment | 2 | 2 |
| equation_no_operator | 2 | 2 |
| not_bibliography | 1 | 1 |
| equation_fragment | 1 | 1 |
| table_too_small | 1 | 1 |
| exponent_flattened | 1 | 1 |
| table_no_columns | 1 | 0 |

## Chunk types and dropped elements

| | before | after |
|---|---|---|
| chunks: bibliography | 44 | 44 |
| chunks: body | 181 | 181 |
| chunks: caption | 31 | 31 |
| chunks: equation | 24 | 24 |
| chunks: table | 37 | 39 |
| dropped: figure_text | 532 | 532 |
| dropped: image_text | 6 | 6 |
| dropped: page_number | 119 | 119 |
| dropped: rotated_text | 419 | 419 |
| dropped: running_head | 66 | 66 |

## Text lost (6-word sequences of a before-element found in no after-chunk or kept element)

- none

## Real sentences now only inside table chunks (possible false-positive tables)

- none

## Flags that are new for their region

- none

## Checks that see numbers

`compare.py`'s lost-text check only looks at sequences of words, so it can't see a missing number. Two direct checks were added:

- **Non-table text.** Every non-table chunk's text, compared in order for each paper:
  - 1706.03762v7: 41 → 41, 0 differ
  - 2410.00037v1: 126 → 126, 0 differ
  - 2507.07955v2: 113 → 113, 0 differ
- **Cell values.** Each table element's cell tokens (the words in its rows, `|` removed), compared as a multiset: 32 → 32 tables, **0 tokens lost, 0 gained**.

There are 2 more table chunks (37 → 39) because rows now carry their empty cells. That makes them wider, which pushes large tables over the size where they get split into parts.
