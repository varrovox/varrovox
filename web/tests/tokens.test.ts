import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const tokensPath = path.resolve(__dirname, '../src/styles/tokens.css');

function stripComments(css: string): string {
  return css.replace(/\/\*[\s\S]*?\*\//g, '');
}

function extractBlockBody(css: string, selectorRegex: RegExp): string {
  const match = selectorRegex.exec(css);
  assert.ok(match, `Could not find CSS block matching ${selectorRegex}`);
  const openIdx = match.index + match[0].length - 1;
  let depth = 1;
  let i = openIdx + 1;
  while (i < css.length && depth > 0) {
    if (css[i] === '{') depth++;
    else if (css[i] === '}') depth--;
    i++;
  }
  assert.equal(depth, 0, `Unclosed CSS block for ${selectorRegex}`);
  return css.slice(openIdx + 1, i - 1);
}

function parseColorDecls(block: string): Map<string, string> {
  const map = new Map<string, string>();
  const re = /(--(?:color-[a-z0-9-]+|shadow-overlay))\s*:\s*([^;]+);/g;
  let m: RegExpExecArray | null;
  while ((m = re.exec(block)) !== null) {
    map.set(m[1], m[2].trim().replace(/\s+/g, ' '));
  }
  return map;
}

function parseColorScheme(block: string): string | null {
  const m = /color-scheme\s*:\s*([^;]+);/.exec(block);
  return m ? m[1].trim() : null;
}

test('reader theme scopes define identical colour tokens to :root and stay in sync with light/dark media blocks', () => {
  const raw = stripComments(fs.readFileSync(tokensPath, 'utf8'));

  const rootBody = extractBlockBody(raw, /(?:^|\n)\s*:root\s*\{/);
  const darkMediaBody = extractBlockBody(raw, /@media\s*\(\s*prefers-color-scheme\s*:\s*dark\s*\)\s*\{/);
  const darkRootBody = extractBlockBody(darkMediaBody, /:root\s*\{/);
  const lightScopeBody = extractBlockBody(raw, /(?:^|\n)\s*\.theme-light\s*\{/);
  const darkScopeBody = extractBlockBody(raw, /(?:^|\n)\s*\.theme-dark\s*\{/);
  const sepiaScopeBody = extractBlockBody(raw, /(?:^|\n)\s*\.theme-sepia\s*\{/);

  const rootColors = parseColorDecls(rootBody);
  const darkMediaColors = parseColorDecls(darkRootBody);
  const lightScopeColors = parseColorDecls(lightScopeBody);
  const darkScopeColors = parseColorDecls(darkScopeBody);
  const sepiaScopeColors = parseColorDecls(sepiaScopeBody);

  assert.ok(rootColors.size >= 25, `Expected full colour token set in :root, got ${rootColors.size}`);

  const rootNames = [...rootColors.keys()].sort();
  assert.deepEqual([...darkMediaColors.keys()].sort(), rootNames, 'dark media :root token names must match :root');
  assert.deepEqual([...lightScopeColors.keys()].sort(), rootNames, '.theme-light token names must match :root');
  assert.deepEqual([...darkScopeColors.keys()].sort(), rootNames, '.theme-dark token names must match :root');
  assert.deepEqual([...sepiaScopeColors.keys()].sort(), rootNames, '.theme-sepia token names must match :root');

  for (const name of rootNames) {
    assert.equal(
      lightScopeColors.get(name),
      rootColors.get(name),
      `.theme-light ${name} must match :root light value`
    );
    assert.equal(
      darkScopeColors.get(name),
      darkMediaColors.get(name),
      `.theme-dark ${name} must match @media (prefers-color-scheme: dark) :root value`
    );
  }

  assert.equal(parseColorScheme(lightScopeBody), 'light');
  assert.equal(parseColorScheme(darkScopeBody), 'dark');
  assert.equal(parseColorScheme(sepiaScopeBody), 'light');
});
