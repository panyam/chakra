// make test-web-client: packs @panyam/chakra-web, installs the tarball into a
// scratch project outside this repo with npm, starts e2eserver, and runs
// consumer.mjs there against it (#547).
import { execFileSync, spawn } from "node:child_process";
import { copyFileSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import net from "node:net";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const pkg = join(dirname(fileURLToPath(import.meta.url)), "..");
const web = join(pkg, "..");
const scratch = mkdtempSync(join(tmpdir(), "chakra-web-acceptance-"));
const run = (cmd, args, cwd) => execFileSync(cmd, args, { cwd, stdio: ["ignore", "pipe", "inherit"], encoding: "utf8" });

const freePort = () =>
  new Promise((resolve) => {
    const s = net.createServer();
    s.listen(0, "127.0.0.1", () => {
      const { port } = s.address();
      s.close(() => resolve(port));
    });
  });

let srv;
let code = 1;
try {
  run("pnpm", ["run", "build"], pkg);
  run("pnpm", ["pack", "--pack-destination", scratch], pkg);
  const tarball = run("sh", ["-c", "ls *.tgz"], scratch).trim();
  writeFileSync(
    join(scratch, "package.json"),
    JSON.stringify({ name: "chakra-web-consumer", private: true, type: "module", dependencies: { "@panyam/chakra-web": `file:./${tarball}` } }),
  );
  run("npm", ["install", "--no-audit", "--no-fund", "--loglevel=error"], scratch);
  copyFileSync(join(pkg, "acceptance", "consumer.mjs"), join(scratch, "consumer.mjs"));

  const bin = join(scratch, "e2eserver");
  run("go", ["build", "-o", bin, "./internal/e2eserver"], web);
  const addr = `127.0.0.1:${await freePort()}`;
  srv = spawn(bin, ["-addr", addr], { cwd: web, stdio: "inherit" });
  const url = `http://${addr}/`;
  const end = Date.now() + 60_000;
  for (;;) {
    try {
      if ((await fetch(url)).ok) break;
    } catch {}
    if (Date.now() > end) throw new Error(`e2eserver did not answer at ${url}`);
    await new Promise((r) => setTimeout(r, 100));
  }

  const consumer = spawn("node", ["consumer.mjs"], { cwd: scratch, stdio: "inherit", env: { ...process.env, SERVER_URL: url } });
  const timer = setTimeout(() => consumer.kill(), 90_000);
  code = await new Promise((resolve) => consumer.on("exit", (c) => resolve(c ?? 1)));
  clearTimeout(timer);
} catch (err) {
  console.error(err.message ?? err);
} finally {
  srv?.kill();
  if (process.env.KEEP_SCRATCH) console.error(`scratch project kept at ${scratch}`);
  else rmSync(scratch, { recursive: true, force: true });
}
process.exit(code);
