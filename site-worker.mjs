// Cloudflare Worker for varrovox.com static assets.
// Runs only for /assets/*.mp3 (via assets.runWorkerFirst) so Safari and iOS
// <audio> receive RFC 9110 206 Partial Content responses with Content-Range.

export function parseByteRange(header, total) {
  if (!header || !/^bytes=/i.test(header)) return { kind: "none" };
  const spec = header.slice("bytes=".length).trim();
  // Multi-range requests fall back to full 200 OK.
  if (!spec || spec.includes(",")) return { kind: "none" };
  const dash = spec.indexOf("-");
  if (dash < 0) return { kind: "none" };
  const startRaw = spec.slice(0, dash).trim();
  const endRaw = spec.slice(dash + 1).trim();

  if (total <= 0) return { kind: "unsatisfiable" };

  if (startRaw === "") {
    if (!/^\d+$/.test(endRaw)) return { kind: "none" };
    const suffix = Number(endRaw);
    if (!Number.isSafeInteger(suffix) || suffix <= 0) return { kind: "unsatisfiable" };
    const len = Math.min(suffix, total);
    return { kind: "range", start: total - len, end: total - 1 };
  }

  if (!/^\d+$/.test(startRaw)) return { kind: "none" };
  const start = Number(startRaw);
  if (!Number.isSafeInteger(start) || start >= total) return { kind: "unsatisfiable" };

  if (endRaw === "") {
    return { kind: "range", start, end: total - 1 };
  }

  if (!/^\d+$/.test(endRaw)) return { kind: "none" };
  const parsedEnd = Number(endRaw);
  if (!Number.isSafeInteger(parsedEnd) || parsedEnd < start) return { kind: "unsatisfiable" };
  return { kind: "range", start, end: Math.min(parsedEnd, total - 1) };
}

function withAcceptRanges(res) {
  const headers = new Headers(res.headers);
  headers.set("Accept-Ranges", "bytes");
  return new Response(res.body, {
    status: res.status,
    statusText: res.statusText,
    headers,
  });
}

function matchesIfRange(ifRangeRaw, assetHeaders) {
  const ifRange = ifRangeRaw.trim();
  if (!ifRange) return false;
  // Entity-tag form (RFC 9110 §13.1.5 requires strong comparison; weak ETags must never match).
  if (ifRange.startsWith('"') || /^W\//i.test(ifRange)) {
    if (/^W\//i.test(ifRange)) return false;
    const etag = (assetHeaders.get("ETag") || "").trim();
    if (!etag || /^W\//i.test(etag)) return false;
    return ifRange === etag;
  }
  // HTTP-date form: compare exact Last-Modified timestamp.
  const lastMod = (assetHeaders.get("Last-Modified") || "").trim();
  if (!lastMod) return false;
  if (ifRange === lastMod) return true;
  const reqTime = Date.parse(ifRange);
  const resTime = Date.parse(lastMod);
  return Number.isFinite(reqTime) && Number.isFinite(resTime) && reqTime === resTime;
}

export default {
  async fetch(request, env) {
    if (request.method !== "GET" && request.method !== "HEAD") {
      return env.ASSETS.fetch(request);
    }

    const rangeHeader = request.headers.get("Range");
    if (!rangeHeader || request.method === "HEAD") {
      const res = await env.ASSETS.fetch(request);
      return res.status === 200 ? withAcceptRanges(res) : res;
    }

    // Strip Range/conditional headers so ASSETS returns the complete file and all _headers rules.
    const assetRes = await env.ASSETS.fetch(new Request(request.url, { method: "GET" }));
    if (assetRes.status !== 200) {
      return assetRes;
    }

    const ifRange = request.headers.get("If-Range");
    if (ifRange && !matchesIfRange(ifRange, assetRes.headers)) {
      return withAcceptRanges(assetRes);
    }

    const buf = await assetRes.arrayBuffer();
    const total = buf.byteLength;
    const parsed = parseByteRange(rangeHeader, total);

    if (parsed.kind === "none") {
      const headers = new Headers(assetRes.headers);
      headers.set("Accept-Ranges", "bytes");
      headers.set("Content-Length", String(total));
      headers.delete("Content-Encoding");
      return new Response(buf, { status: 200, headers });
    }

    if (parsed.kind === "unsatisfiable") {
      const headers = new Headers(assetRes.headers);
      headers.set("Accept-Ranges", "bytes");
      headers.set("Content-Range", `bytes */${total}`);
      headers.set("Cache-Control", "no-store");
      headers.delete("Content-Length");
      headers.delete("Content-Encoding");
      headers.delete("Content-Type");
      headers.delete("ETag");
      return new Response(null, { status: 416, headers });
    }

    const { start, end } = parsed;
    const slice = buf.slice(start, end + 1);
    const headers = new Headers(assetRes.headers);
    headers.set("Accept-Ranges", "bytes");
    headers.set("Content-Range", `bytes ${start}-${end}/${total}`);
    headers.set("Content-Length", String(slice.byteLength));
    headers.delete("Content-Encoding");
    return new Response(slice, { status: 206, headers });
  },
};
