import { Icon, KindA2a, KindActor, KindAgent, KindRelay, type IconGlyph } from './icons';
import { Tooltip } from './Tooltip';
import s from './KindMark.module.css';

/** An actor's kind, as the topology view names it. */
export type ActorKind = 'actor' | 'agent' | 'relay' | 'a2a';

/** How an instanced actor is told from a single one: under the glyph an asterisk (the default), a tray of sheets or three dots. */
export type InstancedTreatment = 'asterisk' | 'tray' | 'dots';

export interface KindMarkProps {
  kind: ActorKind;
  /** Declared with instances, one per key. */
  instanced?: boolean;
  /** How instanced reads (the kit's default the asterisk; the others for comparison). */
  treatment?: InstancedTreatment;
}

const GLYPH: Record<ActorKind, IconGlyph> = { actor: KindActor, agent: KindAgent, relay: KindRelay, a2a: KindA2a };
const WORD: Record<ActorKind, string> = { actor: 'actor', agent: 'agent', relay: 'relay', a2a: 'A2A actor' };

/** The words a mark stands for: "agent", "instanced agent". */
export const kindWords = (kind: ActorKind, instanced?: boolean) => `${instanced ? 'instanced ' : ''}${WORD[kind]}`;

/**
 * A mark: what kind of actor a thing is, in an established glyph each (a block,
 * a sparkle, a fan-out, a plug), in the soft ink at sm. Instanced is a
 * treatment, not another glyph, a small mark under it: the asterisk (the
 * default), three crossing hairlines; the tray, two short hairlines, sheets
 * seen edge on; or three small dots.
 * Named by its words (its tooltip and accessible name), so it teaches itself
 * wherever it appears (a participant's seat, the topology's rows).
 */
export function KindMark({ kind, instanced, treatment = 'asterisk' }: KindMarkProps) {
  const words = kindWords(kind, instanced);
  return (
    <Tooltip label={words}>
      <span className={s.mark} role="img" aria-label={words} data-kind={kind} data-instanced={instanced ? treatment : undefined}>
        <span className={s.ink}><Icon icon={GLYPH[kind]} size="sm" /></span>
        {instanced && treatment === 'tray' && <span className={s.tray} />}
        {instanced && treatment === 'dots' && <span className={s.dots}><span /><span /><span /></span>}
        {instanced && treatment === 'asterisk' && (
          <svg className={s.asterisk} viewBox="0 0 12 12">
            <path d="M6 1V11M1.7 3.5L10.3 8.5M1.7 8.5L10.3 3.5" />
          </svg>
        )}
      </span>
    </Tooltip>
  );
}
