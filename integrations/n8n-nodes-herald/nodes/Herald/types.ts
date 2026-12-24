// Minimal structural n8n contracts used by the Herald nodes. Keeping these
// local avoids depending on n8n's non-permissive packages; n8n loads the
// compiled classes by their runtime shape.

export type JsonObject = Record<string, unknown>;

export interface INodeExecutionData {
  json: JsonObject;
  pairedItem?: { item: number };
}

export interface IExecuteFunctions {
  getInputData(): INodeExecutionData[];
  getNodeParameter(name: string, itemIndex: number, fallback?: unknown): unknown;
  getCredentials(type: string): Promise<JsonObject>;
  continueOnFail?(): boolean;
}

export interface WebhookRequest {
  headers?: Record<string, string | string[] | undefined>;
  rawBody?: string | Buffer;
  body?: unknown;
  method?: string;
}

export interface IHookFunctions {
  getWorkflowStaticData(type: string): JsonObject;
  getNodeWebhookUrl(name: string): string;
  getNodeParameter(name: string, fallback?: unknown): unknown;
  getCredentials(type: string): Promise<JsonObject>;
  getWorkflow(): { id?: string; name?: string };
}

export interface IWebhookFunctions {
  getRequestObject(): WebhookRequest;
  getNodeParameter(name: string, fallback?: unknown): unknown;
  getCredentials(type: string): Promise<JsonObject>;
  getWorkflowStaticData(type: string): JsonObject;
  getNodeWebhookUrl(name: string): string;
  getWorkflow(): { id?: string; name?: string };
}

export interface IWebhookResponse {
  workflowData?: INodeExecutionData[][];
  webhook?: {
    httpCode?: number;
    responseBody?: unknown;
    noWebhookResponse?: boolean;
  };
}

export interface ICredentialTestRequest {
  baseURL?: string;
  url?: string;
  method?: string;
  headers?: Record<string, string>;
}

export interface ICredentialType {
  name: string;
  displayName: string;
  documentationUrl?: string;
  properties: Array<JsonObject>;
  authenticate?: JsonObject;
  test?: { request: ICredentialTestRequest };
}
