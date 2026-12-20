import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';
import { checkExpertHandoff } from './demo_worker_probe.mjs';

test('expert receipts must match the original request, product, group and single simulated recipient', () => {
  const body = { requestId: 'q1', groupId: 'eval-group', userId: 'eval-user' };
  const request = { product: 'nsag', body };
  const reply = { worker_id: 'nsag', requestId: 'q1' };
  const normal = { requestId: 'q1' };
  const escalation = { productId: 'nsag', atUserIds: ['mock-expert-dev'] };
  const batch = { ...normal, escalation };
  for (const needed of [false, true]) {
    const receipt = needed ? batch : normal;
    const matches = (receipts, req = request, result = reply) =>
      checkExpertHandoff(needed, [req], result, receipts).matched;
    assert.ok(matches([receipt]));
    assert.ok(!matches([needed ? normal : batch]));
    assert.ok(!matches([]));
    assert.ok(!matches([receipt, normal]));
    assert.ok(!matches([{ ...receipt, requestId: 'other' }]));
    assert.ok(!matches([receipt], request, { ...reply, requestId: 'other' }));
    assert.ok(!matches([receipt], { ...request, product: 'aisg' }));
    assert.ok(!matches([receipt], { ...request, body: { ...body, groupId: 'other' } }));
    assert.ok(!matches([receipt], { ...request, body: { ...body, userId: 'other' } }));
  }
  for (const change of [
    { productId: 'aisg' }, { atUserIds: [] }, { atUserIds: ['other'] },
    { atUserIds: ['mock-expert-dev', 'other'] },
  ]) {
    const bad = { ...normal, escalation: { ...escalation, ...change } };
    assert.equal(checkExpertHandoff(true, [request], reply, [bad]).matched, false);
  }
});

const cases = process.env.WEKNORA_DEMO_ROUTER_CASES;
test('demo CLI keeps ordinary and escalated NSAG receipts separate', {
  skip: !cases && 'set WEKNORA_DEMO_ROUTER_CASES to a trusted demo checkout',
}, async () => {
  const script = fileURLToPath(new URL('./demo_worker_probe.mjs', import.meta.url));
  const { stdout } = await promisify(execFile)(process.execPath, [script], {
    env: { WEKNORA_DEMO_ROUTER_CASES: cases }, timeout: 30000,
  });
  const rows = stdout.trim().split('\n').map(line => JSON.parse(line));
  for (const [id, needed] of [['expert-no-escalation', false], ['expert-escalates', true]]) {
    const matches = rows.filter(row => row.id === id);
    assert.equal(matches.length, 1, id);
    const [row] = matches;
    assert.equal(row.model, 'not_run');
    assert.equal(row.protocol, true);
    assert.equal(row.raw_cli_reply_matches, true);
    assert.equal(row.request_count, 1);
    assert.equal(row.calls.length, 1);
    assert.equal(row.calls[0].product, 'nsag');
    assert.equal(row.calls[0].receipt, true);
    assert.equal(row.calls[0].matched, true);
    assert.deepEqual(row.expert_handoff, {
      expected: needed, matched: true, batches: 1, escalations: Number(needed),
    });
  }
});
