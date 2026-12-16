package version

// Version is overridden at build time via -ldflags="-X github.com/varrovox/varrovox/server/internal/version.Version=vX.Y.Z".
var Version = "dev"
