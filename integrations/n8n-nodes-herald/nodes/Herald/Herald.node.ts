import {
  buildEmailBody,
  buildPushBody,
  buildSmsBody,
  HeraldApiError,
  heraldRequest,
  parseList,
  parseObjectParameter,
  type HeraldCredentials,
} from './transport';
import type { IExecuteFunctions, INodeExecutionData, JsonObject } from './types';

const CREDENTIAL_TYPE = 'heraldApi';

function paramString(ctx: IExecuteFunctions, name: string, itemIndex: number, fallback = ''): string {
  const value = ctx.getNodeParameter(name, itemIndex, fallback);
  return typeof value === 'string' ? value : value === undefined || value === null ? '' : String(value);
}

function paramRaw(ctx: IExecuteFunctions, name: string, itemIndex: number): unknown {
  return ctx.getNodeParameter(name, itemIndex, '');
}

function optionalObject(value: unknown, label: string): Record<string, unknown> | undefined {
  try {
    return parseObjectParameter(value);
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error);
    throw new Error(`${label} must be a JSON object: ${message}`);
  }
}

export class Herald {
  description = {
    displayName: 'Herald',
    name: 'herald',
    icon: 'file:herald.svg',
    group: ['output'],
    version: 1,
    subtitle: '={{$parameter["operation"] + ": " + $parameter["resource"]}}',
    description: 'Send email, SMS or push notifications through Herald',
    defaults: { name: 'Herald' },
    inputs: ['main'],
    outputs: ['main'],
    credentials: [{ name: CREDENTIAL_TYPE, required: true }],
    properties: [
      {
        displayName: 'Resource',
        name: 'resource',
        type: 'options',
        noDataExpression: true,
        options: [
          { name: 'Email', value: 'email' },
          { name: 'SMS', value: 'sms' },
          { name: 'Push', value: 'push' },
          { name: 'Webhook Endpoint', value: 'webhook' },
          { name: 'Security Settings', value: 'security' },
        ],
        default: 'email',
      },
      {
        displayName: 'Operation',
        name: 'operation',
        type: 'options',
        noDataExpression: true,
        options: [{ name: 'Send', value: 'send', description: 'Send a message' }],
        default: 'send',
        displayOptions: { show: { resource: ['email', 'sms', 'push'] } },
      },
      {
        displayName: 'Operation',
        name: 'webhookOperation',
        type: 'options',
        noDataExpression: true,
        options: [{ name: 'Create', value: 'create', description: 'Create a signed webhook endpoint' }],
        default: 'create',
        displayOptions: { show: { resource: ['webhook'] } },
      },
      {
        displayName: 'Operation',
        name: 'securityOperation',
        type: 'options',
        noDataExpression: true,
        options: [{ name: 'Get', value: 'get', description: 'Read project security settings' }],
        default: 'get',
        displayOptions: { show: { resource: ['security'] } },
      },
      // --- Email -----------------------------------------------------------
      {
        displayName: 'From',
        name: 'emailFrom',
        type: 'string',
        default: '',
        placeholder: 'Herald <news@example.com>',
        required: true,
        displayOptions: { show: { resource: ['email'] } },
      },
      {
        displayName: 'To',
        name: 'emailTo',
        type: 'string',
        default: '',
        placeholder: 'ada@example.com, grace@example.com',
        description: 'Comma-separated recipients (up to 50)',
        required: true,
        displayOptions: { show: { resource: ['email'] } },
      },
      {
        displayName: 'Subject',
        name: 'emailSubject',
        type: 'string',
        default: '',
        description: 'Required unless a template supplies the subject',
        displayOptions: { show: { resource: ['email'] } },
      },
      {
        displayName: 'HTML',
        name: 'emailHtml',
        type: 'string',
        typeOptions: { rows: 4 },
        default: '',
        displayOptions: { show: { resource: ['email'] } },
      },
      {
        displayName: 'Text',
        name: 'emailText',
        type: 'string',
        typeOptions: { rows: 4 },
        default: '',
        displayOptions: { show: { resource: ['email'] } },
      },
      {
        displayName: 'Reply To',
        name: 'emailReplyTo',
        type: 'string',
        default: '',
        displayOptions: { show: { resource: ['email'] } },
      },
      {
        displayName: 'CC',
        name: 'emailCc',
        type: 'string',
        default: '',
        placeholder: 'Comma-separated',
        displayOptions: { show: { resource: ['email'] } },
      },
      {
        displayName: 'BCC',
        name: 'emailBcc',
        type: 'string',
        default: '',
        placeholder: 'Comma-separated',
        displayOptions: { show: { resource: ['email'] } },
      },
      {
        displayName: 'Template ID',
        name: 'emailTemplateId',
        type: 'string',
        default: '',
        description: 'Optional Herald template id (tp_...). Omit HTML/Text when using a template.',
        displayOptions: { show: { resource: ['email'] } },
      },
      {
        displayName: 'Template Variables',
        name: 'emailVariables',
        type: 'string',
        default: '',
        placeholder: '{"name":"Ada"}',
        description: 'Optional JSON object of template variables',
        displayOptions: { show: { resource: ['email'] } },
      },
      {
        displayName: 'Idempotency Key',
        name: 'emailIdempotencyKey',
        type: 'string',
        default: '',
        description: 'Optional Idempotency-Key; repeats with the same payload return the original email',
        displayOptions: { show: { resource: ['email'] } },
      },
      // --- SMS -------------------------------------------------------------
      {
        displayName: 'To',
        name: 'smsTo',
        type: 'string',
        default: '',
        placeholder: '+15551234567',
        description: 'E.164 recipient number',
        required: true,
        displayOptions: { show: { resource: ['sms'] } },
      },
      {
        displayName: 'Body',
        name: 'smsBody',
        type: 'string',
        typeOptions: { rows: 4 },
        default: '',
        required: true,
        displayOptions: { show: { resource: ['sms'] } },
      },
      {
        displayName: 'Sender ID',
        name: 'smsSenderId',
        type: 'string',
        default: '',
        description: 'Optional SMS sender id; defaults to the oldest enabled sender',
        displayOptions: { show: { resource: ['sms'] } },
      },
      {
        displayName: 'Metadata',
        name: 'smsMetadata',
        type: 'string',
        default: '',
        placeholder: '{"campaign":"welcome"}',
        description: 'Optional JSON object stored on the message',
        displayOptions: { show: { resource: ['sms'] } },
      },
      {
        displayName: 'Idempotency Key',
        name: 'smsIdempotencyKey',
        type: 'string',
        default: '',
        displayOptions: { show: { resource: ['sms'] } },
      },
      // --- Push ------------------------------------------------------------
      {
        displayName: 'Subscription ID',
        name: 'pushSubscriptionId',
        type: 'string',
        default: '',
        description: 'Herald push subscription id (psub_...)',
        required: true,
        displayOptions: { show: { resource: ['push'] } },
      },
      {
        displayName: 'Title',
        name: 'pushTitle',
        type: 'string',
        default: '',
        required: true,
        displayOptions: { show: { resource: ['push'] } },
      },
      {
        displayName: 'Body',
        name: 'pushBody',
        type: 'string',
        typeOptions: { rows: 4 },
        default: '',
        required: true,
        displayOptions: { show: { resource: ['push'] } },
      },
      {
        displayName: 'URL',
        name: 'pushUrl',
        type: 'string',
        default: '',
        placeholder: 'https://example.com/inbox',
        description: 'Optional http(s) URL or absolute path opened on click',
        displayOptions: { show: { resource: ['push'] } },
      },
      {
        displayName: 'Sender ID',
        name: 'pushSenderId',
        type: 'string',
        default: '',
        description: 'Optional sender id; must match the subscription bound sender',
        displayOptions: { show: { resource: ['push'] } },
      },
      {
        displayName: 'Metadata',
        name: 'pushMetadata',
        type: 'string',
        default: '',
        placeholder: '{"campaign":"welcome"}',
        description: 'Optional JSON object stored on the message',
        displayOptions: { show: { resource: ['push'] } },
      },
      {
        displayName: 'Idempotency Key',
        name: 'pushIdempotencyKey',
        type: 'string',
        default: '',
        displayOptions: { show: { resource: ['push'] } },
      },
      // --- Webhook Endpoint ------------------------------------------------
      {
        displayName: 'Webhook URL',
        name: 'webhookUrl',
        type: 'string',
        default: '',
        required: true,
        placeholder: 'https://hooks.example.com/herald',
        displayOptions: { show: { resource: ['webhook'] } },
      },
      {
        displayName: 'Events',
        name: 'webhookEvents',
        type: 'string',
        default: 'email.*',
        required: true,
        description: 'Comma-separated event filters (for example email.*, inbound.received)',
        displayOptions: { show: { resource: ['webhook'] } },
      },
      {
        displayName: 'Payload Format',
        name: 'webhookPayloadFormat',
        type: 'options',
        options: [
          { name: 'Herald JSON', value: 'herald' },
          { name: 'Slack', value: 'slack' },
          { name: 'Discord', value: 'discord' },
          { name: 'Microsoft Teams', value: 'teams' },
          { name: 'PagerDuty', value: 'pagerduty' },
        ],
        default: 'herald',
        displayOptions: { show: { resource: ['webhook'] } },
      },
      {
        displayName: 'Description',
        name: 'webhookDescription',
        type: 'string',
        default: '',
        displayOptions: { show: { resource: ['webhook'] } },
      },
    ],
  };

  async execute(this: IExecuteFunctions): Promise<INodeExecutionData[][]> {
    const items = this.getInputData();
    const credentials = (await this.getCredentials(CREDENTIAL_TYPE)) as unknown as HeraldCredentials;
    const results: INodeExecutionData[] = [];
    for (let i = 0; i < items.length; i += 1) {
      try {
        const resource = paramString(this, 'resource', i, 'email');
        let response: JsonObject;
        if (resource === 'webhook') {
          const whOp = paramString(this, 'webhookOperation', i, 'create');
          if (whOp !== 'create') throw new Error(`Unsupported Herald webhook operation: ${whOp}`);
          const whUrl = paramString(this, 'webhookUrl', i).trim();
          const whEvents = parseList(paramString(this, 'webhookEvents', i, 'email.*'));
          if (!whUrl) throw new Error('Webhook URL is required');
          if (whEvents.length === 0) throw new Error('At least one event is required');
          const body: Record<string, unknown> = {
            url: whUrl,
            events: whEvents,
            payload_format: paramString(this, 'webhookPayloadFormat', i, 'herald') || 'herald',
          };
          const desc = paramString(this, 'webhookDescription', i).trim();
          if (desc) body.description = desc;
          response = await heraldRequest(credentials, 'POST', '/v1/webhook-endpoints', body);
        } else if (resource === 'security') {
          const secOp = paramString(this, 'securityOperation', i, 'get');
          if (secOp !== 'get') throw new Error(`Unsupported Herald security operation: ${secOp}`);
          response = await heraldRequest(credentials, 'GET', '/v1/settings/security');
        } else if (resource === 'email') {
          const operation = paramString(this, 'operation', i, 'send');
          if (operation !== 'send') throw new Error(`Unsupported Herald operation: ${operation}`);
          const variables = optionalObject(paramRaw(this, 'emailVariables', i), 'Template Variables');
          const body = buildEmailBody({
            from: paramString(this, 'emailFrom', i),
            to: parseList(paramString(this, 'emailTo', i)),
            subject: paramString(this, 'emailSubject', i),
            html: paramString(this, 'emailHtml', i),
            text: paramString(this, 'emailText', i),
            reply_to: paramString(this, 'emailReplyTo', i),
            cc: parseList(paramString(this, 'emailCc', i)),
            bcc: parseList(paramString(this, 'emailBcc', i)),
            template_id: paramString(this, 'emailTemplateId', i),
            variables,
          });
          response = await heraldRequest(
            credentials,
            'POST',
            '/v1/emails',
            body,
            paramString(this, 'emailIdempotencyKey', i),
          );
        } else if (resource === 'sms') {
          const operation = paramString(this, 'operation', i, 'send');
          if (operation !== 'send') throw new Error(`Unsupported Herald operation: ${operation}`);
          const metadata = optionalObject(paramRaw(this, 'smsMetadata', i), 'Metadata');
          const body = buildSmsBody({
            to: paramString(this, 'smsTo', i),
            body: paramString(this, 'smsBody', i),
            sender_id: paramString(this, 'smsSenderId', i),
            metadata,
          });
          response = await heraldRequest(
            credentials,
            'POST',
            '/v1/sms/messages',
            body,
            paramString(this, 'smsIdempotencyKey', i),
          );
        } else if (resource === 'push') {
          const operation = paramString(this, 'operation', i, 'send');
          if (operation !== 'send') throw new Error(`Unsupported Herald operation: ${operation}`);
          const metadata = optionalObject(paramRaw(this, 'pushMetadata', i), 'Metadata');
          const body = buildPushBody({
            subscription_id: paramString(this, 'pushSubscriptionId', i),
            title: paramString(this, 'pushTitle', i),
            body: paramString(this, 'pushBody', i),
            url: paramString(this, 'pushUrl', i),
            sender_id: paramString(this, 'pushSenderId', i),
            metadata,
          });
          response = await heraldRequest(
            credentials,
            'POST',
            '/v1/push/messages',
            body,
            paramString(this, 'pushIdempotencyKey', i),
          );
        } else {
          throw new Error(`Unsupported Herald resource: ${resource}`);
        }
        results.push({ json: response, pairedItem: { item: i } });
      } catch (error) {
        if (this.continueOnFail?.()) {
          const json: JsonObject = {
            error: error instanceof Error ? error.message : String(error),
          };
          if (error instanceof HeraldApiError) {
            json.status = error.status;
            json.code = error.code;
          }
          results.push({ json, pairedItem: { item: i } });
          continue;
        }
        throw error;
      }
    }
    return [results];
  }
}
