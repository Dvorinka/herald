import type { ICredentialType } from '../nodes/Herald/types';

export class HeraldApi implements ICredentialType {
  name = 'heraldApi';
  displayName = 'Herald API';
  documentationUrl = 'https://github.com/Dvorinka/herald/blob/main/docs/api.md';

  properties = [
    {
      displayName: 'Base URL',
      name: 'baseUrl',
      type: 'string',
      default: 'https://herald.example.com',
      placeholder: 'https://herald.example.com',
      description: 'Herald API origin (for example https://herald.example.com)',
      required: true,
    },
    {
      displayName: 'API Key',
      name: 'apiKey',
      type: 'string',
      typeOptions: { password: true },
      default: '',
      description: 'Herald API key (hk_...) with scopes for the resources you use',
      required: true,
    },
    {
      displayName: 'Project',
      name: 'project',
      type: 'string',
      default: '',
      description: 'Optional project slug sent as Herald-Project; leave empty when the key infers its workspace',
    },
    {
      displayName: 'Webhook Secret',
      name: 'webhookSecret',
      type: 'string',
      typeOptions: { password: true },
      default: '',
      description: 'Optional whsec_ endpoint secret for trigger verification when not auto-registered',
    },
  ];

  authenticate = {
    type: 'generic',
    properties: {
      headers: {
        Authorization: '=Bearer {{$credentials.apiKey}}',
        'Herald-Project': '={{$credentials.project}}',
      },
    },
  };

  test = {
    request: {
      baseURL: '={{$credentials.baseUrl}}',
      url: '/v1/domains',
      method: 'GET' as const,
      headers: {
        Authorization: '=Bearer {{$credentials.apiKey}}',
        'Herald-Project': '={{$credentials.project}}',
      },
    },
  };
}
