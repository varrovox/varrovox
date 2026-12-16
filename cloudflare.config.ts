export default {
  worker: {
    name: "varrovox-site",
    compatibilityDate: "2026-12-15",
    entrypoint: "./site-worker.mjs",
    env: {
      ASSETS: { type: "assets" },
    },
    assets: {
      htmlHandling: "auto-trailing-slash",
      notFoundHandling: "404-page",
      runWorkerFirst: ["/assets/*.mp3"],
    },
    domains: ["varrovox.com"],
    observability: {
      enabled: true,
      traces: { enabled: true },
    },
  },
};
