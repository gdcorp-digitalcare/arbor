/** Joins class names, dropping the falsy ones (a condition that did not hold, a class a module lacks). */
export function cn(...names: Array<string | false | null | undefined>): string {
  return names.filter(Boolean).join(' ');
}
