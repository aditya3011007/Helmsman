/** @type {import('next').NextConfig} */
const nextConfig = {
  // Standalone output → a slim Docker runtime image (only the server + traced deps).
  output: "standalone",
  // The monorepo root is two levels up; tracing must start there so the
  // workspace-hoisted node_modules + @helmsman/shared-types are included.
  outputFileTracingRoot: new URL("../../", import.meta.url).pathname,
  // shared-types ships compiled ESM; transpiling it keeps Next's bundler happy
  // across the workspace symlink.
  transpilePackages: ["@helmsman/shared-types"],
  reactStrictMode: true,
};

export default nextConfig;
