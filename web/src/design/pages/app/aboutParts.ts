/*
 * Reading the app's capability sheet (data/sheet.ts reads it back into its parts) for the Overview: the README's prose
 * without the sentence the introduction already says, the actors, the participants and the sections the page lays
 * under or beside them. The sheet's Markdown is rendered by the kit's Markdown, never as HTML.
 */
import { useMemo } from 'react';
import type { AppOverviewView } from '../../data/appViews';
import { sectionOfSheet, sheetPartsOf, type SheetRow } from '../../data/sheet';

/** The sections the side or the head already shows; the rest go under. */
const PLACED = new Set(['About', 'Actors', 'People']);

/**
 * The About's prose without the words the intro already says: where its first
 * paragraph opens with the served summary (the README's first sentence, when
 * the bundle declares none), that sentence is cut from it, the rest kept.
 */
export function withoutSummary(prose: string, summary?: string): string {
  const blocks = prose.trim().split(/\n\s*\n/);
  if (!summary) return prose.trim();
  const i = blocks.findIndex((b) => b.trim() !== '' && !/^(#|[-*+] |\d+[.)] |>|\||```|~~~|<)/.test(b.trim()));
  if (i < 0) return prose.trim();
  const para = blocks[i]!.split('\n').map((l) => l.trim()).join(' ');
  if (!para.startsWith(summary)) return prose.trim();
  const left = para.slice(summary.length).trim();
  return (left ? [...blocks.slice(0, i), left, ...blocks.slice(i + 1)] : [...blocks.slice(0, i), ...blocks.slice(i + 1)]).join('\n\n').trim();
}

/** The sheet's parts as the Overview lays them out. */
export function useAboutParts(view: AppOverviewView) {
  const parts = useMemo(() => (view.sheet ? sheetPartsOf(view.sheet.markdown) : undefined), [view.sheet]);
  if (view.sheetUnread || !parts) return undefined;
  const about = sectionOfSheet(parts, 'About');
  const people = sectionOfSheet(parts, 'People');
  return {
    rest: about ? withoutSummary(about.prose, view.head.summary) : '',
    actors: sectionOfSheet(parts, 'Actors')?.rows ?? [],
    people: people && (people.rows.length > 0 || people.prose) ? people : undefined,
    under: parts.sections.filter((x) => !PLACED.has(x.title)),
    described: new Map((view.sheet?.actors ?? []).filter((a) => a.description).map((a) => [a.name, a.description!])),
  };
}

/** An actor's one line: its row's text without its kind, which the mark shows (`exposed root · may send to archivist`). */
export function actorLine(row: SheetRow): string {
  const kind = row.cells.find((c) => c.key === 'kind')?.value;
  const parts = row.text.split(' · ');
  return (kind && parts[0] === kind ? parts.slice(1) : parts).join(' · ');
}
