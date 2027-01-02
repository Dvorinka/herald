import test from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import { Herald } from '../dist/nodes/Herald/Herald.node.js';
import { HeraldTrigger } from '../dist/nodes/Herald/HeraldTrigger.node.js';
import { HeraldApi } from '../dist/credentials/HeraldApi.credentials.js';
import { computeSignature } from '../dist/nodes/Herald/signature.js';

const key = Buffer.from('01234567890123456789012345678901', 'utf8');
const secret = `whsec_${key.toString('base64')}`;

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

function readBody(req) {
  return new Promise((resolve) => {
    const chunks = [];
    req.on('data', (chunk) => chunks.push(chunk));
    req.on('end', () => resolve(Buffer.concat(chunks).toString('utf8')));
  });
}

function executionContext({ params, credentials, continueOnFail = false, items = [{ json: {} }] }) {
  return {
    getInputData: () => items,
    getNodeParameter: (name, _itemIndex, fallback) => (name in params ? params[name] : fallback),
    getCredentials: async (type) => {
      assert.equal(type, 'heraldApi');
      return credentials;
    },
    continueOnFail: () => continueOnFail,
  };
}

test('Herald node sends email, SMS and push requests with expected paths and bodies', async () => {
  const seen = [];
  await withServer(
    async (req, res) => {
      const body = JSON.parse(await readBody(req));
      seen.push({ method: req.method, url: req.url, headers: req.headers, body });
      res.writeHead(201, { 'content-type': 'application/json' });
      res.end(JSON.stringify({ id: `obj_${seen.length}`, status: 'queued' }));
    },
    async (baseUrl) => {
      const credentials = { baseUrl, apiKey: 'hk_test', project: 'acme' };
      const node = new Herald();

      const email = await node.execute.call(
        executionContext({
          credentials,
          params: {
            resource: 'email',
            operation: 'send',
            emailFrom: 'Herald <news@example.com>',
            emailTo: 'ada@example.com, grace@example.com',
            emailSubject: 'Hello',
            emailHtml: '<p>Hello</p>',
            emailText: 'Hello',
            emailCc: 'cc@example.com',
            emailReplyTo: 'reply@example.com',
            emailIdempotencyKey: 'email-key',
          },
        }),
      );
      assert.deepEqual(email[0][0].json, { id: 'obj_1', status: 'queued' });
      assert.deepEqual(email[0][0].pairedItem, { item: 0 });

      const sms = await node.execute.call(
        executionContext({
          credentials,
          params: {
            resource: 'sms',
            operation: 'send',
            smsTo: '+15551234567',
            smsBody: 'Hello SMS',
            smsSenderId: 'sms_1',
            smsMetadata: '{"campaign":"welcome"}',
            smsIdempotencyKey: 'sms-key',
          },
        }),
      );
      assert.equal(sms[0][0].json.id, 'obj_2');

      const push = await node.execute.call(
        executionContext({
          credentials,
          params: {
            resource: 'push',
            operation: 'send',
            pushSubscriptionId: 'psub_1',
            pushTitle: 'Shipment',
            pushBody: 'Delivered',
            pushUrl: '/inbox',
            pushIdempotencyKey: 'push-key',
          },
        }),
      );
      assert.equal(push[0][0].json.id, 'obj_3');
    },
  );

  assert.equal(seen.length, 3);
  assert.equal(seen[0].method, 'POST');
  assert.equal(seen[0].url, '/v1/emails');
  assert.equal(seen[0].headers.authorization, 'Bearer hk_test');
  assert.equal(seen[0].headers['herald-project'], 'acme');
  assert.equal(seen[0].headers['idempotency-key'], 'email-key');
  assert.deepEqual(seen[0].body, {
    from: 'Herald <news@example.com>',
    to: ['ada@example.com', 'grace@example.com'],
    subject: 'Hello',
    html: '<p>Hello</p>',
    text: 'Hello',
    reply_to: 'reply@example.com',
    cc: ['cc@example.com'],
  });

  assert.equal(seen[1].url, '/v1/sms/messages');
  assert.equal(seen[1].headers['idempotency-key'], 'sms-key');
  assert.deepEqual(seen[1].body, {
    to: '+15551234567',
    body: 'Hello SMS',
    sender_id: 'sms_1',
    metadata: { campaign: 'welcome' },
  });

  assert.equal(seen[2].url, '/v1/push/messages');
  assert.equal(seen[2].headers['idempotency-key'], 'push-key');
  assert.deepEqual(seen[2].body, {
    subscription_id: 'psub_1',
    title: 'Shipment',
    body: 'Delivered',
    url: '/inbox',
  });
});

test('Herald node uses template variables and honours continueOnFail', async () => {
  await withServer(
    async (req, res) => {
      const body = JSON.parse(await readBody(req));
      if (body.from === 'bad@example.com') {
        res.writeHead(422, { 'content-type': 'application/json' });
        res.end(JSON.stringify({ error: { code: 'domain_not_verified', message: 'domain not verified' } }));
        return;
      }
      res.writeHead(201, { 'content-type': 'application/json' });
      res.end(JSON.stringify({ id: 'em_template', status: 'queued' }));
    },
    async (baseUrl) => {
      const credentials = { baseUrl, apiKey: 'hk_test' };
      const node = new Herald();
      const templated = await node.execute.call(
        executionContext({
          credentials,
          params: {
            resource: 'email',
            operation: 'send',
            emailFrom: 'news@example.com',
            emailTo: 'ada@example.com',
            emailTemplateId: 'tp_1',
            emailVariables: '{"name":"Ada"}',
          },
        }),
      );
      assert.equal(templated[0][0].json.id, 'em_template');

      const failed = await node.execute.call(
        executionContext({
          credentials,
          continueOnFail: true,
          params: {
            resource: 'email',
            operation: 'send',
            emailFrom: 'bad@example.com',
            emailTo: 'ada@example.com',
            emailSubject: 'Hi',
          },
        }),
      );
      assert.equal(failed[0][0].json.code, 'domain_not_verified');
      assert.equal(failed[0][0].json.status, 422);
      assert.match(failed[0][0].json.error, /domain not verified/);

      await assert.rejects(
        () =>
          node.execute.call(
            executionContext({
              credentials,
              params: {
                resource: 'email',
                operation: 'send',
                emailFrom: 'bad@example.com',
                emailTo: 'ada@example.com',
                emailSubject: 'Hi',
              },
            }),
          ),
        (error) => error.code === 'domain_not_verified' && error.status === 422,
      );
      await assert.rejects(
        () =>
          node.execute.call(
            executionContext({
              credentials,
              params: {
                resource: 'email',
                operation: 'send',
                emailFrom: 'news@example.com',
                emailTo: 'ada@example.com',
                emailVariables: 'not json',
              },
            }),
          ),
        /Template Variables must be a JSON object/,
      );
    },
  );
});

test('HeraldTrigger registers, checks and deletes its Herald webhook endpoint', async () => {
  const calls = [];
  const endpoints = new Map();
  await withServer(
    async (req, res) => {
      const bodyText = await readBody(req);
      const body = bodyText ? JSON.parse(bodyText) : undefined;
      calls.push({ method: req.method, url: req.url, headers: req.headers, body });
      const match = req.url.match(/^\/v1\/webhook-endpoints\/(.+)$/);
      if (req.method === 'POST' && req.url === '/v1/webhook-endpoints') {
        const id = 'we_1';
        endpoints.set(id, { id, ...body, status: 'enabled' });
        res.writeHead(201, { 'content-type': 'application/json' });
        res.end(JSON.stringify({ id, ...body, status: 'enabled', secret }));
        return;
      }
      if (match) {
        const id = decodeURIComponent(match[1]);
        if (!endpoints.has(id)) {
          res.writeHead(404, { 'content-type': 'application/json' });
          res.end(JSON.stringify({ error: { code: 'not_found', message: 'webhook endpoint not found' } }));
          return;
        }
        if (req.method === 'GET') {
          res.writeHead(200, { 'content-type': 'application/json' });
          res.end(JSON.stringify(endpoints.get(id)));
          return;
        }
        if (req.method === 'DELETE') {
          endpoints.delete(id);
          res.writeHead(204);
          res.end();
          return;
        }
      }
      res.writeHead(404, { 'content-type': 'application/json' });
      res.end(JSON.stringify({ error: { code: 'not_found', message: 'no route' } }));
    },
    async (baseUrl) => {
      const trigger = new HeraldTrigger();
      const methods = trigger.webhookMethods.default;
      const staticData = {};
      const ctx = {
        getWorkflowStaticData: () => staticData,
        getNodeWebhookUrl: (name) => {
          assert.equal(name, 'default');
          return 'https://n8n.example.com/webhook/herald';
        },
        getNodeParameter: (name, fallback) =>
          name === 'events' ? 'email.delivered, email.bounced' : fallback,
        getCredentials: async () => ({ baseUrl, apiKey: 'hk_test', project: 'acme' }),
        getWorkflow: () => ({ id: 'wf1', name: 'Notify team' }),
      };
      assert.equal(await methods.checkExists.call(ctx), false);
      assert.equal(await methods.create.call(ctx), true);
      assert.equal(staticData.heraldWebhookEndpointId, 'we_1');
      assert.equal(staticData.heraldWebhookSecret, secret);
      const createCall = calls[0];
      assert.equal(createCall.method, 'POST');
      assert.equal(createCall.headers.authorization, 'Bearer hk_test');
      assert.equal(createCall.headers['herald-project'], 'acme');
      assert.deepEqual(createCall.body, {
        url: 'https://n8n.example.com/webhook/herald',
        events: ['email.delivered', 'email.bounced'],
        description: 'n8n workflow: Notify team',
      });

      assert.equal(await methods.checkExists.call(ctx), true);
      endpoints.delete('we_1');
      assert.equal(await methods.checkExists.call(ctx), false);
      assert.equal(staticData.heraldWebhookEndpointId, undefined);
      assert.equal(staticData.heraldWebhookSecret, undefined);

      assert.equal(await methods.create.call(ctx), true);
      assert.equal(staticData.heraldWebhookEndpointId, 'we_1');
      assert.equal(await methods.delete.call(ctx), true);
      assert.equal(endpoints.size, 0);
      assert.equal(staticData.heraldWebhookEndpointId, undefined);
      assert.equal(staticData.heraldWebhookSecret, undefined);
      // Deleting an already removed endpoint still succeeds (404 ignored).
      assert.equal(await methods.delete.call(ctx), true);
    },
  );
});

test('HeraldTrigger verifies Standard Webhooks signatures and returns the parsed event', async () => {
  const trigger = new HeraldTrigger();
  const payload = { type: 'email.delivered', created_at: '2026-12-24T12:00:00Z', data: { email_id: 'em_1' } };
  const rawBody = JSON.stringify(payload);
  const id = 'msg_01JABC';
  const ts = Math.floor(Date.now() / 1000);
  const signature = computeSignature(secret, id, String(ts), rawBody);

  const contextFor = (request, staticData = {}, credentials = {}) => ({
    getRequestObject: () => request,
    getNodeParameter: (_name, fallback) => fallback,
    getCredentials: async () => ({ baseUrl: 'http://unused', apiKey: 'hk_test', ...credentials }),
    getWorkflowStaticData: () => staticData,
    getNodeWebhookUrl: () => '',
    getWorkflow: () => ({}),
  });

  const valid = await trigger.webhook.call(
    contextFor(
      {
        headers: {
          'Webhook-Id': id,
          'Webhook-Timestamp': String(ts),
          'Webhook-Signature': signature,
        },
        rawBody,
      },
      { heraldWebhookSecret: secret },
    ),
  );
  assert.deepEqual(valid, { workflowData: [[{ json: payload }]] });

  // Falls back to the credential's optional webhookSecret when static data has none.
  const viaCredential = await trigger.webhook.call(
    contextFor(
      {
        headers: { 'webhook-id': id, 'webhook-timestamp': String(ts), 'webhook-signature': signature },
        body: rawBody,
      },
      {},
      { webhookSecret: secret },
    ),
  );
  assert.deepEqual(viaCredential, { workflowData: [[{ json: payload }]] });

  const tampered = await trigger.webhook.call(
    contextFor(
      {
        headers: { 'webhook-id': id, 'webhook-timestamp': String(ts), 'webhook-signature': signature },
        rawBody: `${rawBody} `,
      },
      { heraldWebhookSecret: secret },
    ),
  );
  assert.equal(tampered.webhook.httpCode, 401);
  assert.equal(tampered.webhook.responseBody.error, 'invalid_signature');
  assert.equal(tampered.workflowData, undefined);

  const missing = await trigger.webhook.call(contextFor({ headers: {}, rawBody }, { heraldWebhookSecret: secret }));
  assert.equal(missing.webhook.httpCode, 401);

  const badJson = '{"type":';
  const badJsonSig = computeSignature(secret, id, String(ts), badJson);
  const invalidJson = await trigger.webhook.call(
    contextFor(
      {
        headers: { 'webhook-id': id, 'webhook-timestamp': String(ts), 'webhook-signature': badJsonSig },
        rawBody: badJson,
      },
      { heraldWebhookSecret: secret },
    ),
  );
  assert.equal(invalidJson.webhook.httpCode, 400);
  assert.equal(invalidJson.webhook.responseBody.error, 'invalid_json');

  const arrayPayload = '[1,2,3]';
  const arraySig = computeSignature(secret, id, String(ts), arrayPayload);
  const wrapped = await trigger.webhook.call(
    contextFor(
      {
        headers: { 'webhook-id': id, 'webhook-timestamp': String(ts), 'webhook-signature': arraySig },
        rawBody: arrayPayload,
      },
      { heraldWebhookSecret: secret },
    ),
  );
  assert.deepEqual(wrapped, { workflowData: [[{ json: { data: [1, 2, 3] } }]] });
});

test('HeraldApi credential exposes base URL, API key, project, webhook secret and a test request', () => {
  const credential = new HeraldApi();
  assert.equal(credential.name, 'heraldApi');
  assert.equal(credential.displayName, 'Herald API');
  const names = credential.properties.map((prop) => prop.name);
  assert.deepEqual(names, ['baseUrl', 'apiKey', 'project', 'webhookSecret']);
  const apiKey = credential.properties.find((prop) => prop.name === 'apiKey');
  assert.equal(apiKey.typeOptions.password, true);
  const webhookSecret = credential.properties.find((prop) => prop.name === 'webhookSecret');
  assert.equal(webhookSecret.typeOptions.password, true);
  assert.equal(credential.test.request.url, '/v1/domains');
  assert.equal(credential.test.request.method, 'GET');
  assert.match(credential.authenticate.properties.headers.Authorization, /Bearer/);
});

test('HeraldTrigger description registers a POST webhook and events parameter', () => {
  const trigger = new HeraldTrigger();
  assert.equal(trigger.description.name, 'heraldTrigger');
  assert.deepEqual(trigger.description.webhooks[0].httpMethod, 'POST');
  assert.equal(trigger.description.webhooks[0].name, 'default');
  assert.equal(trigger.description.credentials[0].name, 'heraldApi');
  assert.ok(trigger.description.properties.some((prop) => prop.name === 'events'));
  const node = new Herald();
  assert.equal(node.description.name, 'herald');
  assert.deepEqual(
    node.description.properties.find((prop) => prop.name === 'resource').options.map((option) => option.value),
    ['email', 'sms', 'push', 'webhook', 'security'],
  );
  assert.ok(node.description.properties.some((prop) => prop.name === 'webhookPayloadFormat'));
  assert.ok(node.description.properties.some((prop) => prop.name === 'securityOperation'));
});

test('Herald node creates formatted webhook and reads security settings', async () => {
  const calls = [];
  const origFetch = globalThis.fetch;
  globalThis.fetch = async (url, init) => {
    calls.push({ url, method: init.method, body: init.body ? JSON.parse(init.body) : undefined });
    return { ok: true, status: 200, text: async () => JSON.stringify({ ok: true }) };
  };
  try {
    const node = new Herald();
    const makeCtx = (params) => ({
      getInputData: () => [{ json: {} }],
      getCredentials: async () => ({ baseUrl: 'https://herald.example.com', apiKey: 'hk_test' }),
      getNodeParameter: (name, _i, fallback) => (name in params ? params[name] : fallback),
    });
    await node.execute.call(makeCtx({
      resource: 'webhook',
      webhookOperation: 'create',
      webhookUrl: 'https://hooks.slack.com/services/T0/B0/X',
      webhookEvents: 'email.failed, email.bounced',
      webhookPayloadFormat: 'slack',
      webhookDescription: 'Ops alerts',
    }));
    await node.execute.call(makeCtx({
      resource: 'security',
      securityOperation: 'get',
    }));
    assert.equal(calls.length, 2);
    assert.equal(calls[0].method, 'POST');
    assert.equal(calls[0].url, 'https://herald.example.com/v1/webhook-endpoints');
    assert.equal(calls[0].body.payload_format, 'slack');
    assert.deepEqual(calls[0].body.events, ['email.failed', 'email.bounced']);
    assert.equal(calls[1].method, 'GET');
    assert.equal(calls[1].url, 'https://herald.example.com/v1/settings/security');
  } finally {
    globalThis.fetch = origFetch;
  }
});
