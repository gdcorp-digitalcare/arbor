import type { MouseEvent, ReactNode } from 'react';
import { href, routes } from '../console/paths';
import s from './EntityRef.module.css';

export type EntityKind = 'app' | 'revision' | 'release' | 'ingress' | 'placement' | 'actor' | 'session' | 'node' | 'partition';

/** Where the entity is: what its address needs. A session and an actor are an app's (a session's address is under its app), so they name it. */
type EntityPlace =
  | {
      kind: Exclude<EntityKind, 'actor' | 'session'>;
      /** The entity's own name or id: the revision (`r2`), the release's version, the ingress, placement, node or partition; for an app it may be left out (`app` names it). */
      id?: string;
      /** The app it belongs to (a revision, release, ingress, partition), or the app itself. */
      app?: string;
      session?: undefined;
    }
  | {
      kind: 'actor' | 'session';
      /** The actor's name; for a session it may be left out (`session` names it). */
      id?: string;
      /** The app the session is of. */
      app: string;
      /** The session it belongs to (an actor), or the session itself. */
      session?: string;
    };

export type EntityRefProps = EntityPlace & {
  /** What is shown; the id when left out. */
  children?: ReactNode;
  /** The weight of the sentence around it: medium where the fact line sets its facts in medium. */
  weight?: 'regular' | 'medium';
  /** Where the page has a drawer for the kind (an actor on Topology, a session on Sessions, a node on Nodes): a plain click opens it instead of navigating (the href stays the page's, for a new tab); the drawer carries Open page. */
  peek?: () => void;
};

/** The route an entity reference resolves to, from console/paths.ts. */
export function entityRoute({ kind, id, app, session }: EntityPlace): string {
  const a = app ?? '';
  const i = id ?? '';
  switch (kind) {
    case 'app': return routes.app(app ?? i);
    case 'revision': return routes.revision(a, i);
    case 'release': return routes.release(a, i);
    case 'ingress': return routes.deployments(a, i);
    case 'placement': return routes.nodes({ placement: i });
    case 'node': return routes.nodes({ node: i });
    case 'actor': return routes.actor(a, session ?? '', i);
    case 'session': return routes.session(a, session ?? i);
    case 'partition': return routes.sessions(a, i);
  }
}

/**
 * A reference to an Arbor entity (an app, a revision, a release, an ingress, a
 * placement, an actor, a session, a node, a partition) as a link to it, in the
 * face of the text it sits in: its size, its ink, its weight (medium where the
 * fact line is medium), a hairline underline in the strong rule, the accent ink
 * on hover and focus. Every ref in running text or a table cell is one; an
 * IdTag beside a linked name stays the copy control, never a link.
 */
export function EntityRef({ children, weight = 'regular', peek, ...place }: EntityRefProps) {
  const { kind, id, app, session } = place;
  const shown = children ?? id ?? (kind === 'session' ? session : app) ?? session;
  // with peek, still the page's address (a new tab, a copied link), but a plain click opens the drawer
  const onClick = peek ? (e: MouseEvent<HTMLAnchorElement>) => {
    if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    peek();
  } : undefined;
  return <a className={s.ref} data-weight={weight} data-kind={kind} data-peek={peek ? '' : undefined} href={href(entityRoute(place))} onClick={onClick}>{shown}</a>;
}
