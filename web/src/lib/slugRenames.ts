export type RenamableKind = 'series' | 'authors' | 'collections';

const ROUTE = /^\/(series|authors|collections)\/([^/?]+)(\/.*|\?.*)?$/;

function decode(part: string): string {
  try {
    return decodeURIComponent(part);
  } catch {
    return part;
  }
}

/**
 * Remembers slugs that changed in this session when a series, author or collection was
 * renamed, so history entries still pointing at the old address can be sent to the new one
 * instead of a "not found" page.
 */
export class SlugRenames {
  private readonly moved = new Map<string, string>();

  record(kind: RenamableKind, from: string, to: string): void {
    if (!from || !to || from === to) return;
    // Renaming back makes the old address real again.
    this.moved.delete(`${kind}/${to}`);
    this.moved.set(`${kind}/${from}`, to);
  }

  /**
   * The current path for `path`, or null when nothing on it was renamed. `stillExists`
   * lets the caller veto a redirect when something else has since taken the old slug.
   */
  resolve(
    path: string,
    stillExists?: (kind: RenamableKind, slug: string) => boolean
  ): string | null {
    const m = ROUTE.exec(path);
    if (!m) return null;
    const kind = m[1] as RenamableKind;
    let slug = decode(m[2]);
    let changed = false;
    for (let hops = 0; hops < 8; hops++) {
      const next = this.moved.get(`${kind}/${slug}`);
      if (next === undefined) break;
      if (stillExists?.(kind, slug)) break;
      slug = next;
      changed = true;
    }
    return changed ? `/${kind}/${encodeURIComponent(slug)}${m[3] ?? ''}` : null;
  }
}

export const slugRenames = new SlugRenames();
