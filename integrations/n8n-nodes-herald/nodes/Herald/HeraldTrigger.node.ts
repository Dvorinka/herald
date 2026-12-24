import {
  HeraldApiError,
  heraldRequest,
  parseList,
  type HeraldCredentials,
} from './transport';
import {
  extractRawBody,
  readHeader,
  verifyHeraldSignature,
  WebhookSignatureError,
} from './signature';
import type {
  IHookFunctions,
  IWebhookFunctions,
  IWebhookResponse,
  JsonObject,
} from './types';

const CREDENTIAL_TYPE = 'heraldApi';
const ENDPOINT_ID_KEY = 'heraldWebhookEndpointId';
const SECRET_KEY = 'heraldWebhookSecret';

function eventList(value: unknown): string[] {
  const events = parseList(value);
  if (events.length === 0) throw new Error('Select at least one Herald webhook event');
  return events;
}

function staticString(data: JsonObject, key: string): string {
  const value = data[key];
  return typeof value === 'string' ? value : '';
}

function clearStatic(data: JsonObject): void {
  delete data[ENDPOINT_ID_KEY];
  delete data[SECRET_KEY];
}

export class HeraldTrigger {
  description = {
    displayName: 'Herald Trigger',
    name: 'heraldTrigger',
    icon: 'file:herald.svg',
    group: ['trigger'],
    version: 1,
    description: 'Starts a workflow when Herald delivers a signed webhook event',
    defaults: { name: 'Herald Trigger' },
    inputs: [],
    outputs: ['main'],
    credentials: [{ name: CREDENTIAL_TYPE, required: true }],
    webhooks: [
      {
        name: 'default',
        httpMethod: 'POST',
        responseMode: 'onReceived',
        path: '',
      },
    ],
    properties: [
      {
        displayName: 'Events',
        name: 'events',
        type: 'string',
        default: 'email.delivered, email.bounced, email.complained',
        placeholder: 'email.delivered, email.bounced, inbound.received',
        description:
          'Comma-separated Herald event names or wildcard patterns (for example email.*). The webhook endpoint is registered and removed automatically when the workflow activates or deactivates.',
        required: true,
      },
    ],
  };

  webhookMethods = {
    default: {
      async checkExists(this: IHookFunctions): Promise<boolean> {
        const data = this.getWorkflowStaticData('node');
        const id = staticString(data, ENDPOINT_ID_KEY);
        if (!id) return false;
        const credentials = (await this.getCredentials(CREDENTIAL_TYPE)) as unknown as HeraldCredentials;
        try {
          await heraldRequest(credentials, 'GET', `/v1/webhook-endpoints/${encodeURIComponent(id)}`);
          return true;
        } catch (error) {
          if (error instanceof HeraldApiError && error.status === 404) {
            clearStatic(data);
            return false;
          }
          throw error;
        }
      },

      async create(this: IHookFunctions): Promise<boolean> {
        const credentials = (await this.getCredentials(CREDENTIAL_TYPE)) as unknown as HeraldCredentials;
        const data = this.getWorkflowStaticData('node');
        const url = this.getNodeWebhookUrl('default');
        if (!url) throw new Error('Herald could not determine this workflow webhook URL');
        const events = eventList(this.getNodeParameter('events', ''));
        const workflow = this.getWorkflow();
        const label = (workflow.name || workflow.id || 'n8n').slice(0, 200);
        const created = await heraldRequest(credentials, 'POST', '/v1/webhook-endpoints', {
          url,
          events,
          description: `n8n workflow: ${label}`,
        });
        const id = created.id;
        const secret = created.secret;
        if (typeof id !== 'string' || !id) {
          throw new Error('Herald did not return a webhook endpoint id');
        }
        data[ENDPOINT_ID_KEY] = id;
        if (typeof secret === 'string' && secret) data[SECRET_KEY] = secret;
        return true;
      },

      async delete(this: IHookFunctions): Promise<boolean> {
        const data = this.getWorkflowStaticData('node');
        const id = staticString(data, ENDPOINT_ID_KEY);
        if (!id) return true;
        const credentials = (await this.getCredentials(CREDENTIAL_TYPE)) as unknown as HeraldCredentials;
        try {
          await heraldRequest(credentials, 'DELETE', `/v1/webhook-endpoints/${encodeURIComponent(id)}`);
        } catch (error) {
          if (!(error instanceof HeraldApiError && error.status === 404)) throw error;
        }
        clearStatic(data);
        return true;
      },
    },
  };

  async webhook(this: IWebhookFunctions): Promise<IWebhookResponse> {
    const request = this.getRequestObject();
    const credentials = (await this.getCredentials(CREDENTIAL_TYPE)) as unknown as HeraldCredentials;
    const data = this.getWorkflowStaticData('node');
    const secret = staticString(data, SECRET_KEY) || (credentials.webhookSecret ?? '').trim();
    const rawBody = extractRawBody(request);
    try {
      verifyHeraldSignature({
        secret,
        id: readHeader(request.headers, 'webhook-id'),
        timestamp: readHeader(request.headers, 'webhook-timestamp'),
        signature: readHeader(request.headers, 'webhook-signature'),
        rawBody,
      });
    } catch (error) {
      const message = error instanceof WebhookSignatureError ? error.message : 'invalid webhook signature';
      return {
        webhook: {
          httpCode: 401,
          responseBody: { error: 'invalid_signature', message },
        },
      };
    }
    let payload: unknown;
    try {
      payload = JSON.parse(rawBody.toString('utf8'));
    } catch {
      return {
        webhook: {
          httpCode: 400,
          responseBody: { error: 'invalid_json', message: 'request body is not valid JSON' },
        },
      };
    }
    const json: JsonObject =
      payload && typeof payload === 'object' && !Array.isArray(payload)
        ? (payload as JsonObject)
        : { data: payload };
    return { workflowData: [[{ json }]] };
  }
}
