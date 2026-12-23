#!/usr/bin/env node
// In-repo check bots. Each role is a fixed list of commands; every run leaves
// meta.json, summary.json, summary.md and run.log in a folder outside the repo,
// next to the UAT recordings.
//
//   node bots/run-bot.mjs --role <role> [--dry-run] [--out <dir>]
//   node bots/run-bot.mjs --report            # one table over all past runs
//
// Exit: 0 every step passed, 1 a step failed, 2 bad usage.
import { execFileSync, spawn } from "node:child_process";
import { createWriteStream, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { homedir, tmpdir } from "node:os";
import { dirname, join, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const results = resolve(process.env.UAT_RESULTS_DIR ?? join(homedir(), "hearth-uat", "results"));

// isolated: run with a throwaway HOME so nothing reads or writes the user's
// hearth state.
const STEPS = {
  build: { dir: "go", isolated: true, cmd: ["go", "build", "-o", "{out}/hearth", "./cmd/hearth"], about: "the binary under test" },
  vet: { dir: "go", isolated: true, cmd: ["go", "vet", "-tags", "uat", "./..."], about: "static checks" },
  fmt: { dir: "go", cmd: ["sh", "-c", 'files="$(gofmt -l .)"; [ -z "$files" ] || { echo "$files"; exit 1; }'], about: "gofmt" },
  unit: { dir: "go", isolated: true, cmd: ["go", "test", "-count=1", "-v", "./..."], about: "Go tests" },
  formal: { dir: ".", isolated: true, cmd: ["formal/check.sh"], about: "TLA+, model-based, race and fuzz (needs Java)" },
  uat: { dir: "go", isolated: true, env: { HEARTH_UAT_OUT: "{out}/casts" }, cmd: ["go", "test", "-tags", "uat", "-count=1", "-v", "./uat"], about: "recorded terminal flows" },
  "window-unit": { dir: "apps/hearth-gpui", cmd: ["cargo", "test", "--features", "devtools"], about: "window tests" },
  "window-build": { dir: "apps/hearth-gpui", cmd: ["cargo", "build", "--features", "devtools"], about: "window with its control socket" },
  "window-uat": { dir: ".", cmd: ["python3", "bots/window-uat.py", "--window", "apps/hearth-gpui/target/debug/hearth-gpui", "--hearth", "{out}/hearth", "--out", "{out}/window"], about: "recorded window flows (a window appears)" },
};

const ROLES = {
  go: ["build", "vet", "fmt", "unit"],
  formal: ["formal"],
  uat: ["uat"],
  window: ["build", "window-unit", "window-build", "window-uat"],
  gate: ["build", "vet", "fmt", "unit", "formal", "uat", "window-unit", "window-build", "window-uat"],
};

const usage = (message) => {
  console.error(`${message}\nusage: node bots/run-bot.mjs --role ${Object.keys(ROLES).join("|")} [--dry-run] [--out dir] | --report`);
  process.exit(2);
};

const args = process.argv.slice(2);
let role;
let out;
let dryRun = false;
let report = false;
for (let i = 0; i < args.length; i++) {
  if (args[i] === "--role") role = args[++i];
  else if (args[i] === "--out") out = args[++i];
  else if (args[i] === "--dry-run") dryRun = true;
  else if (args[i] === "--report") report = true;
  else usage(`unknown argument: ${args[i]}`);
}

if (report) {
  const rows = (existsSync(results) ? readdirSync(results).sort() : [])
    .map((name) => join(results, name, "summary.json"))
    .filter(existsSync)
    .map((file) => JSON.parse(readFileSync(file, "utf8")));
  console.log("| run | role | commit | result | failed steps |\n| --- | --- | --- | --- | --- |");
  for (const run of rows) {
    const failed = run.steps.filter((s) => s.status !== "PASS").map((s) => s.name);
    console.log(`| ${run.started} | ${run.role} | ${run.commit} | ${run.ok ? "PASS" : "FAIL"} | ${failed.join(", ")} |`);
  }
  process.exit(0);
}

if (!Object.hasOwn(ROLES, role ?? "")) usage(role ? `unknown role: ${role}` : "missing --role");

const started = new Date().toISOString();
const stamp = started.replace(/[-:]/g, "").replace("T", "-").slice(0, 15);
const outDir = resolve(out ?? join(results, `${stamp}-${role}`));
if (!relative(root, outDir).startsWith("..")) usage(`results must stay outside the repository: ${outDir}`);

const fill = (value) => value.replace("{out}", outDir);
const plan = ROLES[role].map((name) => ({ name, ...STEPS[name], cmd: STEPS[name].cmd.map(fill) }));
if (dryRun) {
  for (const step of plan) console.log(`${step.name.padEnd(12)} (${step.dir}) ${step.cmd.join(" ")}  # ${step.about}`);
  console.log(`results would go to ${outDir}`);
  process.exit(0);
}

const capture = (file, ...a) => {
  try {
    return execFileSync(file, a, { cwd: join(root, "go"), encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] }).trim();
  } catch {
    return "unknown";
  }
};
const meta = { role, started, commit: capture("git", "rev-parse", "--short", "HEAD"), dirty: capture("git", "status", "--porcelain") !== "", go: capture("go", "version") };
mkdirSync(outDir, { recursive: true });
writeFileSync(join(outDir, "meta.json"), JSON.stringify(meta, null, 2) + "\n");
const log = createWriteStream(join(outDir, "run.log"));

const home = mkdtempSync(join(tmpdir(), "hearth-bot-home."));
const goEnv = Object.fromEntries(["GOCACHE", "GOMODCACHE", "GOPATH"].map((key) => [key, capture("go", "env", key)]));

// Test counts, from what go test -v, cargo test and the window UAT print.
function count(text) {
  const tally = (pattern) => (text.match(pattern) ?? []).length;
  let passed = tally(/^\s*--- PASS:/gm);
  let failed = tally(/^\s*--- FAIL:/gm);
  let skipped = tally(/^\s*--- SKIP:/gm);
  for (const m of text.matchAll(/test result: \w+\. (\d+) passed; (\d+) failed; (\d+) ignored/g)) {
    passed += +m[1];
    failed += +m[2];
    skipped += +m[3];
  }
  const window = text.match(/window UAT: (\d+)\/(\d+) passed/);
  if (window) {
    passed += +window[1];
    failed += window[2] - window[1];
  }
  return { passed, failed, skipped };
}

function runStep(step) {
  log.write(`\n=== ${step.name}: ${step.cmd.join(" ")}\n`);
  const t0 = Date.now();
  const extra = Object.fromEntries(Object.entries(step.env ?? {}).map(([k, v]) => [k, fill(v)]));
  const env = { ...process.env, ...(step.isolated ? { ...goEnv, HOME: home } : {}), ...extra };
  return new Promise((done) => {
    let text = "";
    const child = spawn(step.cmd[0], step.cmd.slice(1), { cwd: join(root, step.dir), env, stdio: ["ignore", "pipe", "pipe"] });
    for (const stream of [child.stdout, child.stderr]) {
      stream.on("data", (chunk) => {
        text += chunk;
        log.write(chunk);
      });
    }
    const finish = (code) => done({ name: step.name, status: code === 0 ? "PASS" : "FAIL", code, seconds: Math.round((Date.now() - t0) / 1000), tests: count(text) });
    child.on("error", (error) => {
      log.write(`${error.message}\n`);
      finish(127);
    });
    child.on("close", finish);
  });
}

const steps = [];
let blocked = false;
for (const step of plan) {
  // Without a binary the later steps would only repeat the same failure.
  const result = blocked ? { name: step.name, status: "SKIP", code: null, seconds: 0, tests: count("") } : await runStep(step);
  if (result.status === "FAIL" && step.name.endsWith("build")) blocked = true;
  steps.push(result);
  console.log(`${result.status} ${result.name} (${result.seconds}s, ${result.tests.passed} passed, ${result.tests.failed} failed)`);
}
log.end();
// The module cache is read-only and lives elsewhere; only the fake HOME goes.
rmSync(home, { recursive: true, force: true });

const summary = { ...meta, ok: steps.every((s) => s.status === "PASS"), steps };
writeFileSync(join(outDir, "summary.json"), JSON.stringify(summary, null, 2) + "\n");
writeFileSync(
  join(outDir, "summary.md"),
  [
    `# ${role} — ${summary.ok ? "PASS" : "FAIL"}`,
    "",
    `commit ${meta.commit}${meta.dirty ? " (uncommitted changes)" : ""}, ${meta.started}`,
    "",
    "| step | result | passed | failed | skipped | seconds |",
    "| --- | --- | --- | --- | --- | --- |",
    ...steps.map((s) => `| ${s.name} | ${s.status} | ${s.tests.passed} | ${s.tests.failed} | ${s.tests.skipped} | ${s.seconds} |`),
    "",
  ].join("\n"),
);
console.log(`RESULT_DIR=${outDir}`);
process.exit(summary.ok ? 0 : 1);
