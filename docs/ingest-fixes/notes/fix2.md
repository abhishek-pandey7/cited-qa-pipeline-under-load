Baseline is `data/index/fix1` (the state after fix 1). The ids below are fix-1 ids. In v1 the same chunks were `2410.00037v1#0031` (p14), `#0050` (p22) and `#0058` (p24).

## What changed

Page numbers are now matched by what they are rather than only by a margin cut-off. A page number is a digit-only line that:
- equals the page index plus an offset that's consistent across the paper (the most common offset, found on at least half the pages);
- sits centred in the bottom 15% of the page, or anywhere in the top 10%.

Moshi's numbers sit at 91.5% of the page height, just above v1's 92% cut-off, so all of them leaked. The old cut-off rule is still in place as a fallback.

## Effect

| | fix 1 | fix 2 |
|---|---|---|
| Moshi page numbers dropped | 0 | 66 (one per page) |
| Moshi body elements that are a lone number | 55 | 0 |
| Dynamic Chunking body elements that are a lone number | 1 | 1 |

The remaining Dynamic Chunking one is the `2` of equation (4)'s ½ on p6, an equation fragment that is correctly kept (see fix 4). Some Moshi page numbers had been inside other blocks rather than on their own (`perceived quality. 24`), which is why 66 were dropped against 55 lone ones.

## What it broke or exposed

- **`hyphen_break` 5 → 6.** Moshi `#0067` now reads `re- ported`. The word was hyphenated across a page break, and the page number used to sit between the halves (so the old text was `re- 29 ported`, also wrong). Hyphens are only joined within an element, not across a page break. Not fixed here; it's outside the four fixes.
- **No numbers dropped wrongly.** The rule never fired on a table cell or body line: every one of the 66 dropped numbers equals its page index and sits at the foot of the page.
