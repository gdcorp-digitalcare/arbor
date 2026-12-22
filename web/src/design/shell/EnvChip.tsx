/*
 * The environment's chip in the bar: which environment this console is
 * looking at, always in sight, so an operator tells production from a test
 * environment at a glance. A small pill: a dot in the environment's colour and
 * its name, its health word beside it when given (a steady dot and the word,
 * never a pulse).
 *
 * The colour is the name's, derived the same way everywhere and drawn only
 * from the kit's roles: production's conventional names (prod, production,
 * prd, live) take the bad ink, staging's (staging, stage, preprod, uat) the
 * hazard's, and every other name one of the lanes by a hash of the name
 * (the lanes that read as red or amber left out, so only the conventional
 * names look like a warning).
 *
 * At 1440 to 768 the dot, the name and the health word. At or under 520 the
 * health word goes (its dot stays on the chip's title).
 *
 * The console's bar draws the environment as the breadcrumb's first crumb
 * (EnvCrumb, owner review 2026-11-10: the name shows once, where the way up
 * starts): the same dot in the same colour and the name, a production
 * environment's name in the bad ink, then its health where it is known. The
 * chip stays for a bar without a breadcrumb.
 */
import { cn } from '../cn';
import { hash32 } from '../figure/standOf';
import type { StatusTone } from '../Status';
import s from './EnvChip.module.css';

export type EnvColour = 'prod' | 'staging' | 1 | 2 | 4 | 5 | 7 | 8;

const PROD = new Set(['prod', 'production', 'prd', 'live']);
const STAGING = new Set(['staging', 'stage', 'preprod', 'pre-prod', 'uat']);
const LANES = [1, 2, 4, 5, 7, 8] as const;

/** The environment's colour by its name: production's and staging's conventional names, else a lane by the name's hash. */
export function envColourOf(name: string): EnvColour {
  const n = name.trim().toLowerCase();
  // a name that starts or ends with the convention (`prod-eu`, `eu-production`) is that environment too
  const parts = n.split(/[-_.\s]+/);
  if (parts.some((p) => PROD.has(p))) return 'prod';
  if (parts.some((p) => STAGING.has(p))) return 'staging';
  return LANES[hash32(n) % LANES.length]!;
}

export interface EnvChipProps {
  name: string;
  /** The environment's health in a word (Healthy, Degraded) with its tone; none: not known yet. */
  health?: { tone: StatusTone; word: string };
}

export function EnvChip({ name, health }: EnvChipProps) {
  const colour = envColourOf(name);
  return (
    <span className={s.chip} data-colour={colour} title={`Environment: ${name}${health ? ` · ${health.word.toLowerCase()}` : ''}`}>
      <span className={s.dot} aria-hidden="true" />
      <span className={s.label}>Environment</span>
      <span className={s.name}>{name}</span>
      {health && (
        <span className={cn(s.health, s[health.tone])}>
          <span className={s.hdot} aria-hidden="true" />
          <span className={s.hword}>{health.word}</span>
        </span>
      )}
    </span>
  );
}

export interface EnvCrumbProps extends EnvChipProps {
  /** The narrow bar's form: the dot alone, the name on its title. */
  dotOnly?: boolean;
}

/** The environment as the breadcrumb's first crumb: its dot, its name, and its health as a steady dot and word when known. */
export function EnvCrumb({ name, health, dotOnly = false }: EnvCrumbProps) {
  const colour = envColourOf(name);
  const words = `Environment ${name}${health ? `, ${health.word.toLowerCase()}` : ''}`;
  if (dotOnly) return <span className={s.crumb} data-colour={colour} role="img" aria-label={words} title={words}><span className={s.dot} /></span>;
  return (
    <span className={s.crumb} data-colour={colour} title={words}>
      <span className={s.dot} aria-hidden="true" />
      <span className={s.hidden}>Environment </span>
      <span className={s.crumbName}>{name}</span>
      {health && (
        <span className={cn(s.crumbHealth, s[health.tone])}>
          <span className={s.hdot} aria-hidden="true" />
          <span className={s.hword}>{health.word}</span>
        </span>
      )}
    </span>
  );
}
