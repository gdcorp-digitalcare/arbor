import type { ReactNode } from 'react';
import s from './CardGrid.module.css';

export interface CardGridProps {
  /** The grid's name for assistive technology, which makes it a named region ("Metrics"). */
  label?: string;
  /**
   * At most this many columns, stretched to fill the width (where the grid
   * has the room for them at --card-col; fewer where it has not). For a row
   * whose cards span exactly this many columns, so it ends on the grid's
   * right edge instead of short of it. Without it, as many as fit.
   */
  columns?: 4 | 5 | 6;
  /** Cards, in priority order: the packing keeps the order where it can and fills holes after. */
  children: ReactNode;
}

/**
 * A layout: N cards in fixed increments. The column is --card-col wide (as
 * many as fit, stretched to the width) and the row --card-row tall; each card
 * spans 1 to 3 columns and 1 or 2 rows, and dense flow packs the small ones
 * into the holes the large ones leave, so the order is the priority and the
 * grid has no gaps it can fill. A span never outgrows the grid: under two
 * columns' width every card is one column, under three at most two.
 */
export function CardGrid({ label, columns, children }: CardGridProps) {
  return <section className={s.grid} aria-label={label} data-columns={columns}>{children}</section>;
}

export interface CardProps {
  /** Columns it spans: 1, 2 or 3 (clamped to the columns the grid has). */
  cols?: 1 | 2 | 3;
  /** Rows it spans: 1 or 2. */
  rows?: 1 | 2;
  /** One child, usually a Panel, which fills the cell; a 2-row card's content can pin its foot to the bottom ([data-rows="2"]). */
  children: ReactNode;
}

/** A cell of a CardGrid, its size in the grid's increments. */
export function Card({ cols = 1, rows = 1, children }: CardProps) {
  return <div className={s.card} data-cols={cols} data-rows={rows}>{children}</div>;
}
