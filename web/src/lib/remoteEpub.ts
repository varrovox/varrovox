export interface EPUBManifest {
  version: string;
  sizes: Record<string, number>;
  inline: Record<string, string>;
}

export interface RemoteEPUBLoader {
  loadText(name: string): Promise<string | null>;
  loadBlob(name: string): Promise<Blob | null>;
  getSize(name: string): number;
}

export function buildEPUBEntryUrl(slug: string, entryPath: string, version: string): string {
  const params = new URLSearchParams({ path: entryPath });
  if (version) params.set('v', version);
  return `/api/books/${encodeURIComponent(slug)}/epub/file?${params.toString()}`;
}

export function normalizeEPUBText(text: string): string {
  // Match TextDecoder / Blob.text() BOM stripping: manifest.inline arrives via JSON.parse
  // (which preserves leading U+FEFF), and WebKit's DOMParser rejects U+FEFF or leading
  // whitespace before an <?xml ...?> declaration.
  let out = text.replace(/^\uFEFF+/, '');
  const trimmed = out.replace(/^[ \t\r\n]+/, '');
  if (trimmed.startsWith('<?xml')) {
    out = trimmed;
  }
  return out;
}

export function createRemoteEPUBLoader(
  slug: string,
  manifest: EPUBManifest,
  opts?: { signal?: AbortSignal; fetchFn?: typeof fetch }
): RemoteEPUBLoader {
  const fetchFn = opts?.fetchFn ?? fetch;
  const signal = opts?.signal;
  const sizes = manifest.sizes || {};
  const textCache = new Map<string, string>(
    Object.entries(manifest.inline || {}).map(([name, text]) => [name, normalizeEPUBText(text)])
  );
  const inflightText = new Map<string, Promise<string | null>>();
  const inflightBlob = new Map<string, Promise<Blob | null>>();

  const hasEntry = (name: string): boolean => Object.prototype.hasOwnProperty.call(sizes, name);

  const loadText = async (name: string): Promise<string | null> => {
    if (textCache.has(name)) return textCache.get(name)!;
    if (!hasEntry(name)) return null;
    const pending = inflightText.get(name);
    if (pending) return pending;

    const prom = (async (): Promise<string | null> => {
      const res = await fetchFn(buildEPUBEntryUrl(slug, name, manifest.version), { signal });
      if (res.status === 404) return null;
      if (!res.ok) {
        throw new Error(`Failed to load EPUB entry ${name} (HTTP ${res.status})`);
      }
      const txt = normalizeEPUBText(await res.text());
      if (!signal?.aborted) {
        textCache.set(name, txt);
      }
      return txt;
    })().finally(() => {
      if (inflightText.get(name) === prom) inflightText.delete(name);
    });
    inflightText.set(name, prom);
    return prom;
  };

  const loadBlob = async (name: string): Promise<Blob | null> => {
    if (textCache.has(name)) return new Blob([textCache.get(name)!]);
    if (!hasEntry(name)) return null;
    const pending = inflightBlob.get(name);
    if (pending) return pending;

    const prom = (async (): Promise<Blob | null> => {
      const res = await fetchFn(buildEPUBEntryUrl(slug, name, manifest.version), { signal });
      if (res.status === 404) return null;
      if (!res.ok) {
        throw new Error(`Failed to load EPUB entry ${name} (HTTP ${res.status})`);
      }
      return res.blob();
    })().finally(() => {
      if (inflightBlob.get(name) === prom) inflightBlob.delete(name);
    });
    inflightBlob.set(name, prom);
    return prom;
  };

  const getSize = (name: string): number => (hasEntry(name) ? sizes[name] : 0);

  return { loadText, loadBlob, getSize };
}

export async function openRemoteEPUB(slug: string, manifest: EPUBManifest, signal?: AbortSignal) {
  const { EPUB } = await import('foliate-js/epub.js');
  const loader = createRemoteEPUBLoader(slug, manifest, { signal });
  return new EPUB(loader).init();
}
