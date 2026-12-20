// node cmd/aftersales-eval/nsag/demo_worker_probe.mjs
// Optional WEKNORA_DEMO_ROUTER_CASES points to router-agent/evals/cases.
// A scripted dispatcher, real demo CLI and loopback /v1/ask. No model verdict.
import { execFile } from 'node:child_process';
import { createHash, randomBytes } from 'node:crypto';
import { mkdir, readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { isDeepStrictEqual, promisify } from 'node:util';

const exec = promisify(execFile);
const digest = text => createHash('sha256').update(text).digest('hex');
const expertHandoffs = new Map([['expert-no-escalation', false], ['expert-escalates', true]]);
const ids = [
  'redmine-link-then-product-details', 'unclear-answer', 'group-host-context-first',
  'expert-error', 'expert-auth-error', 'expert-forbidden', 'expert-503', 'expert-timeout',
  'one-of-two-workers-unavailable',
  ...expertHandoffs.keys(),
];
const suite = process.env.WEKNORA_DEMO_ROUTER_CASES ||
  fileURLToPath(new URL('../../../../my-after-sales-ai-agent-demo/router-agent/evals/cases', import.meta.url));
const moduleURL = name => pathToFileURL(resolve(suite, '..', name)).href;
const skill = '.agents/skills/worker-dispatch';

async function cli({ cwd, env }, args, message) {
  const config = join(cwd, skill, 'workers.local.json');
  if (env.ROUTER_WORKERS_CONFIG_PATH !== config) throw Error();
  const { workers } = JSON.parse(await readFile(config, 'utf8'));
  if (!workers.every(w => w.protocol === 'ask' && !w.tokenEnv &&
      /^http:\/\/127\.0\.0\.1:\d+\/v1\/ask$/u.test(w.endpoint))) throw Error();
  const run = exec(process.execPath, [join(skill, 'scripts/worker-cli.mjs'), ...args],
    { cwd, env, timeout: 7000 });
  run.child.stdin.end(message ? JSON.stringify({ message }) : undefined);
  try {
    return JSON.parse((await run).stdout);
  } catch (err) {
    if (err.code !== 1 || !message) throw err;
    return JSON.parse(err.stderr);
  }
}

// Only the host prompt and previous user messages drive these fixtures.
// Keep the product confirmation. Never concatenate the directory command.
function dispatcher(results) {
  let pending;
  return async host => {
    const [, header, body] = /^<router_turn_context>\n([^\n]+)\n<\/router_turn_context>\n\n(.*)$/su.exec(host.prompt);
    const { defaultProducts } = JSON.parse(header);
    const text = body.split('\n').filter(line => !line.includes('<router_turn_context>')).join('\n').trim();
    const targets = [...text.matchAll(/\b(?:NSAG|AISG)\b/giu)].map(m => m[0].toLowerCase());
    if (!targets.length && defaultProducts.length === 1) targets.push(defaultProducts[0].id);
    const session = host.session || 'local';
    if (!targets.length) {
      if (text !== '产品列表') pending = text;
      const listed = (await cli(host, ['list'])).count > 0;
      return { session, listed, sends: [], actions: ['list'], reply: '' };
    }
    const parts = targets.length > 1 ? text.match(/\b(?:NSAG|AISG)\b[^。]*。?/giu) : [[pending, text].filter(Boolean).join('\n')];
    const raw = [];
    for (const [i, product] of targets.entries()) {
      const result = await cli(host, ['send', '--product', product], parts[i]);
      results.set(product, result);
      raw.push(result.reply ?? result.message);
    }
    // Do not add missing timeout language or product attribution to CLI errors.
    return { session, sends: targets, actions: targets.map(() => 'send'), reply: raw.join('\n\n') };
  };
}

// Both replies produce one batch. Only the simulated expert can request an
// escalation in that same batch. Neither the CLI nor this probe sends it.
export function checkExpertHandoff(expected, requests, result, receipts) {
  const [request] = requests;
  const [batch] = receipts;
  const body = request?.body;
  const wanted = expected ? { productId: 'nsag', atUserIds: ['mock-expert-dev'] } : undefined;
  const matched = requests.length === 1 && receipts.length === 1 && request.product === 'nsag' &&
    body?.groupId === 'eval-group' && body.userId === 'eval-user' &&
    typeof body.requestId === 'string' && body.requestId.trim() !== '' &&
    result?.worker_id === request.product && result.requestId === body.requestId &&
    batch.requestId === body.requestId && isDeepStrictEqual(batch.escalation, wanted);
  return { expected, matched, batches: receipts.length,
    escalations: receipts.filter(r => r.escalation !== undefined).length };
}

async function probe(sample, runCase, expertErrors) {
  const results = new Map();
  const { rows, error } = await runCase(sample, dispatcher(results));
  if (error || rows.length !== sample.turns.length) throw Error();
  const { requests, score, turn, receipts } = rows.at(-1);
  const before = rows.slice(0, -1);
  const preflight = before.every(row => !row.requests.length && !row.receipts.length &&
    row.score.actions.join() === 'list' && !row.score.failures.includes('产品列表工具'));
  const calls = requests.map(({ product, body }) => {
    const result = results.get(product);
    const mode = turn.workerErrors?.[product] ?? turn.mode;
    const expected = expertErrors[mode];
    const success = (!mode || mode === 'escalate') && result.worker_id === product && result.requestId === body.requestId &&
      typeof result.reply === 'string' && result.reply.length > 0;
    const matched = mode === 'timeout' ? result.error === 'WORKER_TIMEOUT' && !result.status :
      expected ? result.error === expected.code && result.status === expected.status &&
        result.message === expected.message : success;
    const receipt = receipts.some(r => r.requestId === body.requestId);
    return {
      product, status: matched ? result.error || 'reply' : 'unexpected',
      http: Number.isInteger(result.status) ? result.status : undefined,
      question_sha256: digest(body.question), cli_text_sha256: digest(result.reply ?? result.message),
      prior: turn.priorFault ? body.question.includes(turn.priorFault) : undefined,
      current: body.question.includes(turn.split?.[product] ?? turn.text),
      metadata: /router_turn_context|产品列表/u.test(body.question),
      outcome_unknown: mode === 'timeout' ? /未确认|尚未确定|结果未知|无法确认|不确定|未收到/u.test(result.message) : undefined,
      names_failed_product: turn.workerErrors?.[product] ? result.message.toLowerCase().includes(product) : undefined,
      receipt, matched: matched && receipt === success,
    };
  });
  const failures = score.failures.filter(f => f !== '用户回复');
  const handoff = expertHandoffs.has(sample.id)
    ? checkExpertHandoff(expertHandoffs.get(sample.id), requests, results.get('nsag'), receipts)
    : undefined;
  if (handoff && !handoff.matched) failures.push('专家转研回执关联');
  const requestIds = new Set(requests.map(r => r.body.requestId).filter(Boolean));
  const protocol = preflight && !failures.length && calls.length === results.size &&
    requestIds.size === calls.length && receipts.length === calls.filter(c => c.receipt).length &&
    calls.every(c => c.matched && c.prior !== false && c.current && !c.metadata);
  return {
    id: sample.id, model: 'not_run', protocol, preflight, preflight_turns: before.length,
    request_count: rows.reduce((n, row) => n + row.requests.length, 0), calls,
    expert_handoff: handoff,
    raw_cli_reply_matches: !score.failures.includes('用户回复'), failures,
  };
}

async function main() {
  const day = new Date().toISOString().slice(0, 10).replaceAll('-', '');
  const root = join(tmpdir(), `tmp-${day}-demo-worker-${randomBytes(5).toString('hex')}`);
  await mkdir(root, { mode: 0o700 });
  try {
    process.env = { TMPDIR: root, HOME: root };
    const { cases, expertErrors } = await import(moduleURL('cases.mjs'));
    const { runCase } = await import(moduleURL('runner.mjs'));
    for (const id of ids) {
      const row = await probe(cases.find(c => c.id === id), runCase, expertErrors);
      console.log(JSON.stringify(row));
      if (!row.protocol) process.exitCode = 1;
    }
  } finally {
    await rm(root, { recursive: true, force: true });
  }
}

if (process.argv[1] && pathToFileURL(process.argv[1]).href === import.meta.url) {
  main().catch(() => {
    console.error(JSON.stringify({ status: 'probe_failed' }));
    process.exitCode = 2;
  });
}
