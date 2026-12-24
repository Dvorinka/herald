import test from 'node:test';
import assert from 'node:assert/strict';
import { createHmac } from 'node:crypto';
import {
  computeSignature,
  decodeWebhookSecret,
  extractRawBody,
  readHeader,
  verifyHeraldSignature,
  WebhookSignatureError,
} from '../dist/nodes/Herald/signature.js';

const keyBytes = Buffer.from('01234567890123456789012345678901', 'utf8');
const secret = `whsec_${keyBytes.toString('base64')}`;
const otherSecret = `whsec_${Buffer.from('abcdefghijklmnopqrstuvwxyzabcdef', 'utf8').toString('base64')}`;
const id = 'msg_01JABC';
const ts = 1766577600;
const body = JSON.stringify({ type: 'email.delivered', data: { email_id: 'em_1' } });

test('computeSignature matches Standard Webhooks HMAC-SHA256 over id.timestamp.body', () => {
  const mac = createHmac('sha256', keyBytes);
  mac.update(`${id}.${ts}.`);
  mac.update(body);
  const expected = `v1,${mac.digest('base64')}`;
  assert.equal(computeSignature(secret, id, String(ts), body), expected);
  assert.equal(computeSignature(secret, id, String(ts), Buffer.from(body)), expected);
});

test('decodeWebhookSecret decodes whsec_ base64 and rejects empty or malformed secrets', () => {
  assert.deepEqual(decodeWebhookSecret(secret), keyBytes);
  assert.deepEqual(decodeWebhookSecret(secret.slice('whsec_'.length)), keyBytes);
  assert.throws(() => decodeWebhookSecret(''), WebhookSignatureError);
  assert.throws(() => decodeWebhookSecret('whsec_***'), WebhookSignatureError);
});

test('verifyHeraldSignature accepts a valid signature and rotation-ready multi-signature header', () => {
  const sig = computeSignature(secret, id, String(ts), body);
  assert.doesNotThrow(() =>
    verifyHeraldSignature({ secret, id, timestamp: String(ts), signature: sig, rawBody: body, nowSeconds: ts }),
  );
  assert.doesNotThrow(() =>
    verifyHeraldSignature({
      secret,
      id,
      timestamp: String(ts),
      signature: `${computeSignature(otherSecret, id, String(ts), body)} ${sig}`,
      rawBody: Buffer.from(body),
      nowSeconds: ts + 299,
    }),
  );
});

test('verifyHeraldSignature rejects tampering, wrong keys and stale timestamps', () => {
  const sig = computeSignature(secret, id, String(ts), body);
  assert.throws(
    () =>
      verifyHeraldSignature({
        secret,
        id,
        timestamp: String(ts),
        signature: sig,
        rawBody: `${body} `,
        nowSeconds: ts,
      }),
    /does not match/,
  );
  assert.throws(
    () =>
      verifyHeraldSignature({
        secret: otherSecret,
        id,
        timestamp: String(ts),
        signature: sig,
        rawBody: body,
        nowSeconds: ts,
      }),
    /does not match/,
  );
  assert.throws(
    () =>
      verifyHeraldSignature({
        secret,
        id,
        timestamp: String(ts),
        signature: sig,
        rawBody: body,
        nowSeconds: ts + 301,
      }),
    /tolerance/,
  );
  assert.throws(
    () =>
      verifyHeraldSignature({
        secret,
        id,
        timestamp: String(ts),
        signature: sig,
        rawBody: body,
        toleranceSeconds: 10,
        nowSeconds: ts + 11,
      }),
    /tolerance/,
  );
});

test('verifyHeraldSignature rejects missing headers, bad ids and non-integer timestamps', () => {
  const sig = computeSignature(secret, id, String(ts), body);
  for (const override of [
    { id: undefined },
    { timestamp: undefined },
    { signature: undefined },
    { timestamp: 'yesterday' },
    { id: 'other-id' },
    { signature: 'v2,abc' },
    { secret: '' },
  ]) {
    assert.throws(() =>
      verifyHeraldSignature({
        secret,
        id,
        timestamp: String(ts),
        signature: sig,
        rawBody: body,
        nowSeconds: ts,
        ...override,
      }),
    );
  }
});

test('readHeader and extractRawBody handle n8n webhook request shapes', () => {
  assert.equal(readHeader({ 'Webhook-Id': 'abc' }, 'webhook-id'), 'abc');
  assert.equal(readHeader({ 'webhook-signature': ['v1,a', 'v1,b'] }, 'webhook-signature'), 'v1,a');
  assert.equal(readHeader(undefined, 'webhook-id'), undefined);
  assert.equal(extractRawBody({ rawBody: 'exact' }).toString(), 'exact');
  assert.equal(extractRawBody({ rawBody: Buffer.from('bytes') }).toString(), 'bytes');
  assert.equal(extractRawBody({ body: 'text' }).toString(), 'text');
  assert.equal(extractRawBody({ body: { a: 1 } }).toString(), '{"a":1}');
  assert.equal(extractRawBody({}).length, 0);
});
