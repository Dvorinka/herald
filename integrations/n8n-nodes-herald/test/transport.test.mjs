import test from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import {
  buildEmailBody,
  buildPushBody,
  buildSmsBody,
  HeraldApiError,
  heraldHeaders,
  heraldRequest,
  parseList,
  parseObjectParameter,
} from '../dist/nodes/Herald/transport.js';

async function withServer(handler, run) {
  const server = http.createServer(handler);
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  const { port } = server.address();
  try {
    await run(`http://127.0.0.1:${port}`);
  } finally {
    await new Promise((resolve) => server.close(resolve));
  }
}

function captureRequest(req) {
  return new Promise((resolve) => {
    const chunks = [];
    req.on('data', (chunk) => chunks.push(chunk));
    req.on('end', () => resolve(Buffer.concat(chunks).toString('utf8')));
  });
}

test('heraldHeaders validates credentials and builds optional headers', () => {
  assert.deepEqual(heraldHeaders({ apiKey: ' hk_123 ', project: ' acme ' }, 'key-1', true), {
    Authorization: 'Bearer hk_123',
    Accept: 'application/json',
    'Herald-Project': 'acme',
    'Idempotency-Key': 'key-1',
    'Content-Type': 'application/json',
  });
  assert.deepEqual(heraldHeaders({ apiKey: 'hk_123' }), {
    Authorization: 'Bearer hk_123',
    Accept: 'application/json',
  });
  assert.throws(() => heraldHeaders({ apiKey: '' }), /API key is required/);
});

test('heraldRequest posts JSON with auth headers and parses a successful response', async () => {
  let seen;
  await withServer(
    async (req, res) => {
      const body = await captureRequest(req);
      seen = { method: req.method, url: req.url, headers: req.headers, body };
      res.writeHead(201, { 'content-type': 'application/json' });
      res.end(JSON.stringify({ id: 'em_01', status: 'queued' }));
    },
    async (baseUrl) => {
      const result = await heraldRequest(
        { baseUrl: `${baseUrl}/`, apiKey: 'hk_test', project: 'default' },
        'POST',
        '/v1/emails',
        { from: 'a@example.com', to: ['b@example.com'], subject: 'Hi' },
        'idem-1',
      );
      assert.deepEqual(result, { id: 'em_01', status: 'queued' });
    },
  );
  assert.equal(seen.method, 'POST');
  assert.equal(seen.url, '/v1/emails');
  assert.equal(seen.headers.authorization, 'Bearer hk_test');
  assert.equal(seen.headers['herald-project'], 'default');
  assert.equal(seen.headers['idempotency-key'], 'idem-1');
  assert.equal(seen.headers['content-type'], 'application/json');
  assert.deepEqual(JSON.parse(seen.body), {
    from: 'a@example.com',
    to: ['b@example.com'],
    subject: 'Hi',
  });
});

test('heraldRequest maps Herald error envelopes to HeraldApiError', async () => {
  await withServer(
    (req, res) => {
      res.writeHead(422, { 'content-type': 'application/json' });
      res.end(JSON.stringify({ error: { code: 'domain_not_verified', message: 'domain is not verified' } }));
    },
    async (baseUrl) => {
      await assert.rejects(
        () => heraldRequest({ baseUrl, apiKey: 'hk_test' }, 'POST', '/v1/emails', { from: 'a@b.c', to: ['d@e.f'] }),
        (error) => {
          assert.ok(error instanceof HeraldApiError);
          assert.equal(error.status, 422);
          assert.equal(error.code, 'domain_not_verified');
          assert.equal(error.message, 'domain is not verified');
          return true;
        },
      );
    },
  );
});

test('heraldRequest falls back to HTTP status for non-JSON errors and rejects bad base paths', async () => {
  await withServer(
    (req, res) => {
      res.writeHead(502, { 'content-type': 'text/plain' });
      res.end('upstream down');
    },
    async (baseUrl) => {
      await assert.rejects(
        () => heraldRequest({ baseUrl, apiKey: 'hk_test' }, 'DELETE', '/v1/webhook-endpoints/we_1'),
        (error) => {
          assert.ok(error instanceof HeraldApiError);
          assert.equal(error.status, 502);
          assert.equal(error.code, 'http_error');
          return true;
        },
      );
    },
  );
  await assert.rejects(
    () => heraldRequest({ baseUrl: 'http://localhost', apiKey: 'hk' }, 'GET', 'v1/domains'),
    /must start with/,
  );
  await assert.rejects(
    () => heraldRequest({ baseUrl: '', apiKey: 'hk' }, 'GET', '/v1/domains'),
    /base URL is required/,
  );
});

test('builders omit empty optional fields and validate required inputs', () => {
  assert.equal(parseList('a@example.com, b@example.com;c@example.com').length, 3);
  assert.deepEqual(parseList([' a ', '', 'b']), ['a', 'b']);
  assert.deepEqual(parseList(undefined), []);
  assert.deepEqual(parseObjectParameter('{"x":1}'), { x: 1 });
  assert.equal(parseObjectParameter(''), undefined);
  assert.throws(() => parseObjectParameter('[1]'), /JSON object/);

  assert.deepEqual(
    buildEmailBody({
      from: 'news@example.com',
      to: ['ada@example.com'],
      subject: 'Hi',
      html: '',
      text: '',
      reply_to: '',
      cc: [],
      bcc: [],
      template_id: 'tp_1',
      variables: { name: 'Ada' },
    }),
    {
      from: 'news@example.com',
      to: ['ada@example.com'],
      subject: 'Hi',
      template_id: 'tp_1',
      variables: { name: 'Ada' },
    },
  );
  assert.throws(() => buildEmailBody({ from: '', to: ['a@b.c'] }), /From/);
  assert.throws(() => buildEmailBody({ from: 'a@b.c', to: [] }), /recipient/);

  assert.deepEqual(buildSmsBody({ to: '+15551234567', body: 'Hello', sender_id: '', metadata: {} }), {
    to: '+15551234567',
    body: 'Hello',
  });
  assert.throws(() => buildSmsBody({ to: '', body: 'Hi' }), /To is required/);
  assert.throws(() => buildSmsBody({ to: '+1', body: '' }), /Message body/);

  assert.deepEqual(
    buildPushBody({ subscription_id: 'psub_1', title: 'Hi', body: 'There', url: '', metadata: { a: 1 } }),
    { subscription_id: 'psub_1', title: 'Hi', body: 'There', metadata: { a: 1 } },
  );
  assert.throws(() => buildPushBody({ subscription_id: '', title: 'Hi', body: 'x' }), /Subscription/);
  assert.throws(() => buildPushBody({ subscription_id: 'psub_1', title: '', body: 'x' }), /Title/);
});
