// What the shell tells what it frames. A page reads `useShell()` (the rail's
// current item and whether the rail is collapsed, so its header can name where
// it is when the rail is closed); the Bar reads the drawer's state from the
// same context, which a page has no business with.
import { createContext, useContext } from 'react';

export interface ShellInfo {
  /** The rail's current item's label ("Actors"), when the level has a rail. */
  current?: string;
  /** The rail is folded to its strip. */
  collapsed: boolean;
}

export interface ShellFrame extends ShellInfo {
  /** The level has a rail (so a narrow bar draws the drawer's toggle). */
  hasRail: boolean;
  /** The rail slot's id, for the drawer toggle's aria-controls. */
  railId: string;
  /** The drawer (the rail at or under 768) is open. */
  drawerOpen: boolean;
  toggleDrawer: () => void;
}

export const ShellContext = createContext<ShellFrame | null>(null);

/** The shell around a page: its current rail item and whether the rail is collapsed. Outside a shell, nothing is current and nothing is collapsed. */
export function useShell(): ShellInfo {
  const f = useContext(ShellContext);
  return { current: f?.current, collapsed: f?.collapsed ?? false };
}

/** The frame's own state, for the Bar. */
export function useShellFrame(): ShellFrame | null {
  return useContext(ShellContext);
}
