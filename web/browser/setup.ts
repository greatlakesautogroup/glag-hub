import { build, preview } from "vite";

export default async function setup() {
  await build({ configLoader: "native", logLevel: "error" });
  const server = await preview({ configFile: false, preview: { host: "127.0.0.1", port: 4173, strictPort: true } });
  return () => server.close();
}
