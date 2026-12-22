# Hairline kernel (vendored)

`kernel.js` is the drawing kernel of [`@lucasmarkes/hairline`](https://github.com/lucasmarkes/hairline)
**0.5.1** (its `src/core`, built as one script that assigns `HL`), **unmodified**: the hash in its first
line is the file's own. The npm package publishes only its finished figures, not these helpers, so a
figure of the console's own (the Stand) is drawn over this copy. MIT, see `LICENSE.md`.

- `kernel.js`: the vendored file. Do not edit it; replace it whole with a newer kernel.
- `hl.ts`: the module wrapper. It evaluates the script once and exports its `HL`, typed. (Not `kernel.ts`:
  an import without an extension would resolve to `kernel.js` first.)
- `hairline.d.ts`: types for the helpers, from the index comment at the top of `kernel.js` (the contract).

The kit's rules (src/design/__tests__/design.test.ts) apply to the wrapper and the types, not to `kernel.js`.
