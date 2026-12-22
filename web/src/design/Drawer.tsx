import { createContext, useContext, useEffect, useId, useRef, type FormEvent, type ReactNode } from 'react';
import { Icon } from './icons';
import { X } from './icons';
import { Label, Title } from './Text';
import { IdTag } from './marks';
import { Segmented, type SegmentedProps } from './Field';
import { JsonInput } from './JsonInput';
import s from './Drawer.module.css';

/*
 * The drawer (docs/2026-11-07-design-console-pages.md §2, peek and drill; "drawers share one
 * layout"): a child seen from its parent, one composition every peek uses.
 *
 *   <Drawer open onClose>                       the frame: scrim, sheet, Escape, focus
 *     <DrawerHead kind title id state page>     the kind as an eyebrow, the title, its id tag,
 *       <DrawerTabs …/>                         its state word, Open page and the close; tabs in its foot
 *     </DrawerHead>
 *     <DrawerBody>                              the sections, scrolling between the head and the foot
 *       <DrawerSection title>                   a label and its content:
 *         <DrawerFacts><DrawerFact name/>…      label · value rows
 *         <DrawerFigures><Figure/>…             the unboxed figure row
 *         <DrawerList>…                         a list, rows ruled between them
 *       <DrawerDocument label value/>           a read-only document
 *     </DrawerBody>
 *     <DrawerFoot>…verbs…</DrawerFoot>          the only place a drawer has verbs
 *   </Drawer>
 *
 * A drawer with a form wraps its body and foot in DrawerForm, so the foot's
 * submit is the form's. The head, the body and the foot share one inset.
 */

interface DrawerContextValue {
  titleId: string;
  close: () => void;
}

const DrawerContext = createContext<DrawerContextValue | null>(null);

function useDrawer(part: string): DrawerContextValue {
  const ctx = useContext(DrawerContext);
  if (!ctx) throw new Error(`${part} is a part of a Drawer: render it inside one`);
  return ctx;
}

export interface DrawerProps {
  /** Open: the drawer is shown (its state is the page's URL, `?peek=`, so it deep-links). */
  open: boolean;
  /** Close: Escape, the scrim, the head's close control; the page clears its `?peek=`. */
  onClose: () => void;
  /** The dialog's name where no DrawerHead names it (the head's title names it otherwise). */
  label?: string;
  /** The parts: a DrawerHead, a DrawerBody (or a DrawerForm around the body and the foot), a DrawerFoot. */
  children?: ReactNode;
}

/**
 * The frame: a sheet at the right edge over a scrim. A modal dialog: focus
 * moves into it on open and back to where it was on close, Escape and the
 * scrim close it. At or under 768 (a viewport query) it takes the whole width.
 * Its parts lay themselves out; the frame only stacks them.
 */
export function Drawer({ open, onClose, label, children }: DrawerProps) {
  const titleId = useId();
  const panel = useRef<HTMLDivElement>(null);
  const close = useRef(onClose);
  close.current = onClose;

  useEffect(() => {
    if (!open) return;
    const before = document.activeElement as HTMLElement | null;
    panel.current?.focus();
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') close.current(); };
    document.addEventListener('keydown', onKey);
    return () => {
      document.removeEventListener('keydown', onKey);
      before?.focus?.();
    };
  }, [open]);

  if (!open) return null;
  return (
    <DrawerContext.Provider value={{ titleId, close: () => close.current() }}>
      <div className={s.root}>
        <div className={s.scrim} aria-hidden onClick={() => close.current()} />
        <div
          ref={panel}
          className={s.panel}
          role="dialog"
          aria-modal="true"
          aria-labelledby={label ? undefined : titleId}
          aria-label={label}
          tabIndex={-1}
        >
          {children}
        </div>
      </div>
    </DrawerContext.Provider>
  );
}

export interface DrawerHeadProps {
  /** The entity's kind, as the eyebrow: `Session`, `Step`, `Release`, `Filters`. */
  kind: string;
  /** The entity's name (a number takes its noun: `Step 20`, `Case #1`); it names the dialog. */
  title: ReactNode;
  /** A mark before the title, the entity's own glyph (an actor's KindMark); it is not part of the dialog's name. */
  mark?: ReactNode;
  /** The entity's id, as an IdTag (a copy control) beside the title. */
  id?: string;
  /** Its state word, beside the title: a Status (or what stands in its place, a Retry). */
  state?: ReactNode;
  /** The child's own page, as *Open page* at the right of the eyebrow. */
  page?: { href: string; label?: string };
  /** The head's foot: DrawerTabs, where the drawer has tabs. */
  children?: ReactNode;
}

/** The head: the kind over the title row; Open page and the close at the right; tabs, if any, at its foot. */
export function DrawerHead({ kind, title, mark, id, state, page, children }: DrawerHeadProps) {
  const { titleId, close } = useDrawer('DrawerHead');
  return (
    <header className={s.head}>
      <div className={s.eyebrow}>
        <Label>{kind}</Label>
        <span className={s.actions}>
          {page && <a className={s.open} href={page.href}>{page.label ?? 'Open page'}</a>}
          <button type="button" className={s.close} aria-label="Close" title="Close" onClick={close}>
            <Icon icon={X} size="sm" />
          </button>
        </span>
      </div>
      <div className={s.titleRow}>
        {mark}
        <span className={s.title}><Title level="section" id={titleId}>{title}</Title></span>
        {id && <IdTag id={id} copy />}
        {state}
      </div>
      {children}
    </header>
  );
}

export type DrawerTabsProps = Omit<SegmentedProps, 'size'>;

/** The drawer's tabs: the kit's Segmented, small, in the head's foot. */
export function DrawerTabs(props: DrawerTabsProps) {
  useDrawer('DrawerTabs');
  return <div className={s.tabs}><Segmented size="sm" {...props} /></div>;
}

/** The body: the sections, scrolling between the head and the foot. */
export function DrawerBody({ children }: { children?: ReactNode }) {
  useDrawer('DrawerBody');
  return <div className={s.body}>{children}</div>;
}

export interface DrawerSectionProps {
  /** The section's label; it names the region. Left out, the section is the body's lead (a sentence, a line of facts). */
  title?: string;
  /** A quiet word beside the label: a count, what a row does. Never a verb. */
  aside?: ReactNode;
  children?: ReactNode;
}

/** A section of the body: a label and its content (facts, figures, a list, a document, prose). */
export function DrawerSection({ title, aside, children }: DrawerSectionProps) {
  const id = useId();
  return (
    <section className={s.section} aria-labelledby={title ? id : undefined}>
      {title && (
        <span className={s.sectionHead}>
          <Label as="h3" id={id}>{title}</Label>
          {aside}
        </span>
      )}
      {children}
    </section>
  );
}

/** Label · value rows: the kit's quiet definition list. Its rows are DrawerFacts (or a dt and a dd). */
export function DrawerFacts({ children }: { children?: ReactNode }) {
  return <dl className={s.facts}>{children}</dl>;
}

/** A row of a DrawerFacts: its name as a label, its value beside it. */
export function DrawerFact({ name, children }: { name: ReactNode; children?: ReactNode }) {
  return (
    <div className={s.fact}>
      <dt>{typeof name === 'string' ? <Label>{name}</Label> : name}</dt>
      <dd>{children}</dd>
    </div>
  );
}

/** The figure row: small Figures, unboxed (a drawer is a peek, not a page of cards). */
export function DrawerFigures({ children }: { children?: ReactNode }) {
  return <div className={s.figures} role="group" aria-label="Figures">{children}</div>;
}

/** A list: its rows (li, drawn as the pages draw them), ruled between them. */
export function DrawerList({ label, children }: { label?: string; children?: ReactNode }) {
  return <ul className={s.list} aria-label={label}>{children}</ul>;
}

export interface DrawerDocumentProps {
  /** Its label, above it: the document's name. */
  label: string;
  /** The document: text as it is, anything else as JSON. */
  value: unknown;
  /** How many lines it shows; as many as it has, from 3 to 14, by default. */
  lines?: number;
}

/** A read-only document: JsonInput, read only, under its label. */
export function DrawerDocument({ label, value, lines }: DrawerDocumentProps) {
  const text = typeof value === 'string' ? value : JSON.stringify(value ?? null, null, 2);
  return <JsonInput label={label} value={text} onChange={() => {}} readOnly lines={lines ?? Math.min(14, Math.max(3, text.split('\n').length))} />;
}

/** A form around the body and the foot, so the foot's submit button submits it. */
export function DrawerForm({ onSubmit, label, children }: { onSubmit: (e: FormEvent<HTMLFormElement>) => void; label?: string; children?: ReactNode }) {
  useDrawer('DrawerForm');
  return <form className={s.form} aria-label={label} onSubmit={onSubmit}>{children}</form>;
}

export interface DrawerFootProps {
  /** The verbs: buttons, the form's submit. */
  children?: ReactNode;
  /** A quiet line under the verbs: why one is disabled, what one costs. */
  note?: ReactNode;
  /** The verbs' group name (`Step actions`); `Actions` by default. */
  label?: string;
}

/** The foot: the only place a drawer has verbs, pinned to the sheet's bottom under a hairline. */
export function DrawerFoot({ children, note, label = 'Actions' }: DrawerFootProps) {
  useDrawer('DrawerFoot');
  return (
    <footer className={s.foot}>
      <div className={s.verbs} role="group" aria-label={label}>{children}</div>
      {note && <div className={s.note}>{note}</div>}
    </footer>
  );
}
