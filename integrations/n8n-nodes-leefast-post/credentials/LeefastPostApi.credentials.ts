import type {
	IAuthenticateGeneric,
	ICredentialTestRequest,
	ICredentialType,
	INodeProperties,
} from 'n8n-workflow';

export class LeefastPostApi implements ICredentialType {
	name = 'leefastPostApi';

	displayName = 'Leefast Post API';

	documentationUrl = 'https://post.leefast.com/mcp-server';

	icon = 'file:../nodes/LeefastPost/leefastPost.svg' as const;

	properties: INodeProperties[] = [
		{
			displayName: 'API Key',
			name: 'apiKey',
			type: 'string',
			typeOptions: {
				password: true,
			},
			default: '',
			required: true,
			placeholder: 'pst_...',
			description:
				'Scoped workspace API key (pst_...) created in Leefast Post under App -> Settings -> API Keys. Grant post:read, post:draft, post:media, and/or post:publish scopes as needed.',
		},
		{
			displayName: 'Base URL',
			name: 'baseUrl',
			type: 'string',
			default: 'https://post.leefast.com',
			required: true,
			placeholder: 'https://post.leefast.com',
			description: 'Base URL of the Leefast Post API server (without trailing slash).',
		},
	];

	authenticate: IAuthenticateGeneric = {
		type: 'generic',
		properties: {
			headers: {
				Authorization: '=Bearer {{$credentials.apiKey}}',
			},
		},
	};

	// Uses /api/v1/channels (requires post:read scope and returns HTTP 401 on invalid tokens),
	// unlike /api/v1/auth/me which always returns HTTP 200 with authenticated: false.
	test: ICredentialTestRequest = {
		request: {
			baseURL: '={{$credentials.baseUrl.replace(/\\/+$/, "")}}',
			url: '/api/v1/channels',
			method: 'GET',
		},
	};
}
