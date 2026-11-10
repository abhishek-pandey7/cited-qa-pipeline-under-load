Baseline is `data/index/fix2`. The ids below are fix-2 ids. In v1 they were `2410.00037v1#0031`, `#0013`, `2507.07955v2#0008` and `#0018`.

## What changed

1. **Small caps count as a heading style.** Moshi sets third-level headings in `CMCSC10` (Computer Modern small caps), not bold, and the heading rule only accepted bold. A heading still needs a section number and a block of at most two short rows, so small-caps text elsewhere can't become a heading.
2. **Hyphens are allowed in heading titles.** `2 H-Net Architecture` is bold 14.3pt, built exactly like `1 Introduction`, which was detected. The pattern only allowed a letter, digit or `(` after the first capital, so the hyphen in `H-Net` failed it. This was a regex bug.

## Effect

| | fix 2 | fix 3 |
|---|---|---|
| Moshi headings | 38 | 46 (+3.2.1, 3.2.2, 3.3.1, 3.3.2, 3.4.1, 3.4.2, 3.4.3, 3.4.4) |
| Dynamic Chunking headings | 36 | 37 (+2 H-Net Architecture) |
| Attention headings | 24 | 24 (no change) |

No heading was removed in any paper. `heading_missed` went from 9 to 0. All of Dynamic Chunking's Section 2 chunks now have paths starting `2 H-Net Architecture > …` instead of `1 Introduction > …`.

## What it broke or exposed

- **`float_in_other_section` 26 → 28.** With finer sections, a float's own section and the section of its first mention differ more often (e.g. a table first cited in `3.2.1 Architecture` but placed under `3.2`). That's the detector reacting to finer sections, not damage.
- **Chunks 312 → 317.** A chunk never crosses a section boundary, so more sections means a few more chunks.
