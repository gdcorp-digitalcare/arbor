// The Hairline kernel as a module. kernel.js (vendored unmodified, README.md)
// is a script whose one statement is `var HL = (() => …)()`; imported as a
// module that var would stay private to it, so this wrapper reads the file as
// text and evaluates it once, returning its HL. No global is written, and
// kernel.js stays byte for byte the published file. (Named hl.ts, not
// kernel.ts: an import without an extension would resolve to kernel.js first.)
import source from './kernel.js?raw';
import type { Hairline } from './hairline';

export const HL = new Function(`${source}\nreturn HL;`)() as Hairline;
