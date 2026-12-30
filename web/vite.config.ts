import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { defineConfig, type Plugin } from 'vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';

function varrovoxServiceWorkerManifest(): Plugin {
  let outDir = '../server/internal/api/dist';
  return {
    name: 'varrovox-sw-manifest',
    apply: 'build',
    configResolved(config) {
      outDir = path.resolve(config.root, config.build.outDir);
    },
    closeBundle() {
      const swPath = path.join(outDir, 'sw.js');
      if (!fs.existsSync(swPath)) return;

      // Skip non-EPUB foliate-js format parsers (~54 KB) so PWA install only precaches EPUB chunks.
      const SKIP_PRECACHE_PREFIXES = [
        'assets/mobi-',
        'assets/fb2-',
        'assets/comic-book-',
        'assets/fflate-',
        'assets/fixed-layout-',
        'assets/tts-',
      ];
      const urls: string[] = ['/'];
      const walk = (dir: string, relBase = '') => {
        for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
          const rel = relBase ? `${relBase}/${entry.name}` : entry.name;
          const full = path.join(dir, entry.name);
          if (entry.isDirectory()) {
            walk(full, rel);
          } else if (entry.isFile() && rel !== 'sw.js' && rel !== 'index.html' && !rel.startsWith('.')) {
            const posixRel = rel.split(path.sep).join('/');
            if (SKIP_PRECACHE_PREFIXES.some((p) => posixRel.startsWith(p))) continue;
            urls.push('/' + posixRel);
          }
        }
      };
      walk(outDir);

      // Copy LICENSE and THIRD_PARTY_NOTICES.md into dist/legal/ so the Go binary embeds
      // them for offline/air-gapped deployments (served at /legal/license and /legal/notices),
      // and include those public routes in the SW precache list for offline PWA clients.
      const repoRoot = path.resolve(outDir, '../../../..');
      const altRoot = path.resolve(process.cwd(), '..');
      const legalDir = path.join(outDir, 'legal');
      const legalFileByRoute: Record<string, string> = {};
      const legalPairs: [string, string][] = [
        ['LICENSE', '/legal/license'],
        ['THIRD_PARTY_NOTICES.md', '/legal/notices'],
      ];
      for (const [fname, route] of legalPairs) {
        const src = [path.join(repoRoot, fname), path.join(altRoot, fname)].find((p) =>
          fs.existsSync(p)
        );
        if (src) {
          fs.mkdirSync(legalDir, { recursive: true });
          const dst = path.join(legalDir, fname);
          fs.copyFileSync(src, dst);
          urls.push(route);
          legalFileByRoute[route] = dst;
        }
      }
      urls.sort();

      const hash = createHash('sha256');
      for (const u of urls) {
        hash.update(u);
        const fpath = legalFileByRoute[u] || path.join(outDir, u === '/' ? 'index.html' : u.slice(1));
        if (fs.existsSync(fpath)) hash.update(fs.readFileSync(fpath));
      }
      const version = hash.digest('hex').slice(0, 12);

      let sw = fs.readFileSync(swPath, 'utf8');
      sw = sw
        .replace("'__VARROVOX_CACHE_VERSION__'", JSON.stringify(version))
        .replace('/*__VARROVOX_PRECACHE_URLS__*/ []', JSON.stringify(urls, null, 2));
      fs.writeFileSync(swPath, sw, 'utf8');

      // Keep tracked .gitkeep intact after emptyOutDir so `make build` never dirties git.
      const keepPath = path.join(outDir, '.gitkeep');
      if (!fs.existsSync(keepPath)) {
        fs.writeFileSync(keepPath, '', 'utf8');
      }
    },
  };
}

export default defineConfig({
  plugins: [svelte(), varrovoxServiceWorkerManifest()],
  build: {
    outDir: '../server/internal/api/dist',
    emptyOutDir: true,
  },
  server: {
    port: 5173,
    proxy: {
      '/api': {
        target: process.env.VARROVOX_DEV_API ?? 'http://127.0.0.1:8080',
        changeOrigin: true,
      },
      '/legal': {
        target: process.env.VARROVOX_DEV_API ?? 'http://127.0.0.1:8080',
        changeOrigin: true,
      },
    },
  },
});
