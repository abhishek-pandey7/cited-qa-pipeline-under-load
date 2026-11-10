Baseline is `data/index/fix3`. The ids below are fix-3 ids. In v1 they were `1706.03762v7#0029` (Table 2), `2507.07955v2#0018` (eq. 4), `2410.00037v1#0038` (eq. 6), and `2507.07955v2#0040` (footnote 14 and Table 2).

## What changed

Nothing is repaired: chunk text is byte-for-byte the same as after fix 3. Affected chunks get `extra.suspect_numbers`, a list of `{reason, token}` entries. `token` is the exact text as it appears in the chunk, or empty when the reason covers the whole chunk. A number check can match a sentence's numbers against these tokens and treat matches as low confidence. It can ignore entries whose reason is a footnote marker.

How entries are found, from page geometry rather than text patterns:

| Reason | How it's detected |
|---|---|
| superscript with digits flattened into the text | A span with digits, at most 0.85× the row's main font size, raised more than 15% of that size above the row's baseline. Covers `1020` (10^20), `d2`, `6(Ds)2`, `10−4`, and stage superscripts like `E0` (E^0). |
| subscript digits flattened onto a number | Same, but lowered, and only directly after a digit. |
| footnote marker glued to the preceding word | A raised number matching a footnote number on the same page, not after a digit or a minus sign. Examples: `checkpoints6`, `Siri2`. |
| looks like a power of ten with its exponent flattened | Text backup for the above: `3.3 · 1018`. |
| control or private-use glyphs where brackets or braces were lost | U+0000-001F or U+E000-F8FF in the text (eq. 4's big parentheses, Moshi eq. 4's brace). |
| equation assembled from N text blocks | The equation was merged from 2 or more blocks, so fractions and layout may be lost. |
| equation text missing | The equation came out as only its number (Moshi eq. 6). |
| probably holds the flattened content of equation N | Body text overlapping an equation that came out empty. |
| stray piece of equation / part of an equation split into several pieces | A tiny numeric body element, or another equation element, inside an equation's band (eq. 4's `2` and its denominator). |

## Effect

- 90 of 317 chunks carry at least one entry. 61 have a real number risk (34 body, 15 equations, 8 tables, 4 captions); the other 29 carry only footnote markers.
- Everything the audit flags as number damage carries an entry: `exponent_flattened`, `bad_glyph`, and `equation_fragment`.
- The two `equation_no_operator` chunks (Moshi p19) are not marked. They're `{{context}}`, a prompt template misclassified as an equation, and contain no numbers.

## What it broke, or what the marks miss

- Audit flags don't move (90 → 90): the audit has no detector for this metadata, and the text is unchanged.
- **Inline fractions whose numerator isn't raised enough are missed,** and so are subscripts not following a digit (`N0`, `D1` from N_0 and D_1). By design, subscript indices aren't values.
- **Stage superscripts in Dynamic Chunking (`E0`, `D0`, `N0`, `L0`) are marked as "superscript with digits".** They're notation rather than values, and they make up about a third of the remaining superscript entries. A number check that only reads numbers next to units or comparisons won't be affected by them.
- **The first attempt labelled every raised number "superscript"** (63 of 181 body chunks), which would make a number check distrust a third of the body text. Splitting out footnote markers fixed most of that. Finding footnote numbers needed a direct look at small rows, because Moshi's multi-line footnotes don't pass `is_footnote` (a separate, older issue). One exponent, `10−6`, was briefly mislabelled a footnote marker because footnote 6 was on the same page; a raised number after a minus sign or digit is now never a footnote marker.
