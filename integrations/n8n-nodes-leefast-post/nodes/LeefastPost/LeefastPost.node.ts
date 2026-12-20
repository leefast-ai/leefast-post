import type {
	IDataObject,
	IExecuteFunctions,
	INodeExecutionData,
	INodeType,
	INodeTypeDescription,
	JsonObject,
} from 'n8n-workflow';
import { NodeApiError, NodeConnectionTypes, NodeOperationError } from 'n8n-workflow';
import {
	apiRequest,
	buildTargets,
	CREDENTIAL_NAME,
	normalizeBaseUrl,
	normalizeRfc3339,
	parseCsvList,
	parseJsonObject,
	parseThreadSegments,
	signedUploadPut,
} from './helpers';

function redactSecrets(message: string): string {
	return message.replace(/pst_[A-Za-z0-9]+/g, 'pst_[redacted]').replace(/sig=[^&\s]+/g, 'sig=[redacted]');
}

async function executePost(
	ctx: IExecuteFunctions,
	baseUrl: string,
	operation: string,
	i: number,
): Promise<IDataObject[]> {
	const node = ctx.getNode();

	if (operation === 'createDraft' || operation === 'schedule' || operation === 'publishNow') {
		const channelIds = parseCsvList(ctx.getNodeParameter('channelIds', i, '') as string);
		if (channelIds.length === 0) {
			throw new NodeOperationError(
				node,
				'At least one Channel ID is required. Run Channel -> List Connected Channels to inspect channel IDs.',
				{ itemIndex: i },
			);
		}

		const content = (ctx.getNodeParameter('content', i, '') as string) ?? '';
		const additionalFields = ctx.getNodeParameter('additionalFields', i, {}) as IDataObject;
		const threadSegments = parseThreadSegments(additionalFields.threadSegments, node, i);
		if (!content.trim() && (!threadSegments || threadSegments.length === 0)) {
			throw new NodeOperationError(node, 'Content (or Thread Segments) must not be empty.', { itemIndex: i });
		}

		const masterContent = content.trim() ? content : threadSegments![0];
		const syncState = additionalFields.syncState === 'custom' ? 'custom' : 'synced';
		const firstComment =
			typeof additionalFields.firstComment === 'string' && additionalFields.firstComment.trim()
				? additionalFields.firstComment.trim()
				: undefined;
		const mediaIds = parseCsvList(additionalFields.mediaIds);
		const platformMeta = parseJsonObject(additionalFields.platformMeta, 'Platform Metadata', node, i);

		let mode = 'draft_awaiting_approval';
		if (operation === 'createDraft') {
			const draftMode = ctx.getNodeParameter('draftMode', i, 'draft_awaiting_approval') as string;
			mode = draftMode === 'draft' ? 'draft' : 'draft_awaiting_approval';
		} else if (operation === 'schedule') {
			mode = 'schedule';
		} else if (operation === 'publishNow') {
			mode = 'publish_now';
		}

		const body: IDataObject = {
			mode,
			master_content: masterContent,
			media_ids: mediaIds,
			targets: buildTargets(channelIds, masterContent, syncState, firstComment, threadSegments, platformMeta) as unknown as IDataObject[],
		};

		if (operation === 'schedule') {
			const scheduledAtRaw = ctx.getNodeParameter('scheduledAt', i, '') as string;
			body.scheduled_at = normalizeRfc3339(scheduledAtRaw, node, i);
			body.exact_launch_mode = Boolean(ctx.getNodeParameter('exactLaunchMode', i, false));
		}

		const headers: IDataObject = {};
		if (typeof additionalFields.idempotencyKey === 'string' && additionalFields.idempotencyKey.trim()) {
			headers['Idempotency-Key'] = additionalFields.idempotencyKey.trim();
		}

		const res = await apiRequest(ctx, baseUrl, 'POST', '/api/v1/posts', { body, headers });
		return [res];
	}

	if (operation === 'dryRun') {
		const content = (ctx.getNodeParameter('content', i, '') as string) ?? '';
		if (!content.trim()) {
			throw new NodeOperationError(node, 'Content is required for dry-run validation.', { itemIndex: i });
		}
		const channelId = ((ctx.getNodeParameter('channelId', i, '') as string) ?? '').trim();
		const additionalFields = ctx.getNodeParameter('additionalFields', i, {}) as IDataObject;
		const platformMeta = parseJsonObject(additionalFields.platformMeta, 'Platform Metadata', node, i);

		const body: IDataObject = {
			channel_id: channelId,
			content,
			first_comment: typeof additionalFields.firstComment === 'string' ? additionalFields.firstComment : '',
		};
		if (platformMeta) {
			body.platform_meta = platformMeta;
		}
		const res = await apiRequest(ctx, baseUrl, 'POST', '/api/v1/posts/dry-run', { body });
		return [res];
	}

	if (operation === 'get') {
		const postId = ((ctx.getNodeParameter('postId', i, '') as string) ?? '').trim();
		if (!postId) {
			throw new NodeOperationError(node, 'Post ID is required.', { itemIndex: i });
		}
		const res = await apiRequest(ctx, baseUrl, 'GET', `/api/v1/posts/${encodeURIComponent(postId)}`);
		return [res];
	}

	if (operation === 'list') {
		const filters = ctx.getNodeParameter('filters', i, {}) as IDataObject;
		const qs: IDataObject = {};
		for (const [paramKey, queryKey] of [
			['status', 'status'],
			['channelId', 'channel_id'],
			['from', 'from'],
			['to', 'to'],
		] as const) {
			const val = filters[paramKey];
			if (typeof val === 'string' && val.trim()) {
				qs[queryKey] = val.trim();
			}
		}
		const res = await apiRequest(ctx, baseUrl, 'GET', '/api/v1/posts', { qs });
		const posts = Array.isArray(res.posts) ? (res.posts as IDataObject[]) : [];
		return posts;
	}

	if (operation === 'retryFailed') {
		const postId = ((ctx.getNodeParameter('postId', i, '') as string) ?? '').trim();
		if (!postId) {
			throw new NodeOperationError(node, 'Post ID is required.', { itemIndex: i });
		}
		const res = await apiRequest(ctx, baseUrl, 'POST', `/api/v1/posts/${encodeURIComponent(postId)}/retry-failed`);
		return [res];
	}

	throw new NodeOperationError(node, `Unsupported Post operation: "${operation}".`, { itemIndex: i });
}

async function executeChannel(
	ctx: IExecuteFunctions,
	baseUrl: string,
	operation: string,
	i: number,
): Promise<IDataObject[]> {
	const node = ctx.getNode();

	if (operation === 'list') {
		const options = ctx.getNodeParameter('channelOptions', i, {}) as IDataObject;
		const res = await apiRequest(ctx, baseUrl, 'GET', '/api/v1/channels');
		if (options.includeCatalog === true) {
			return [res];
		}
		const channels = Array.isArray(res.channels) ? (res.channels as IDataObject[]) : [];
		return channels;
	}

	if (operation === 'getTikTokCreatorInfo') {
		const channelId = ((ctx.getNodeParameter('channelId', i, '') as string) ?? '').trim();
		if (!channelId) {
			throw new NodeOperationError(node, 'Channel ID is required.', { itemIndex: i });
		}
		const res = await apiRequest(
			ctx,
			baseUrl,
			'GET',
			`/api/v1/channels/${encodeURIComponent(channelId)}/tiktok-creator-info`,
		);
		return [res];
	}

	throw new NodeOperationError(node, `Unsupported Channel operation: "${operation}".`, { itemIndex: i });
}

async function executeMedia(
	ctx: IExecuteFunctions,
	baseUrl: string,
	operation: string,
	i: number,
): Promise<IDataObject[]> {
	const node = ctx.getNode();

	if (operation === 'upload') {
		const binaryPropertyName = ((ctx.getNodeParameter('binaryPropertyName', i, 'data') as string) ?? 'data').trim();
		const mediaOptions = ctx.getNodeParameter('mediaOptions', i, {}) as IDataObject;
		const binaryMeta = ctx.helpers.assertBinaryData(i, binaryPropertyName);
		const buffer = await ctx.helpers.getBinaryDataBuffer(i, binaryPropertyName);

		const filename =
			(typeof mediaOptions.filename === 'string' && mediaOptions.filename.trim()) ||
			binaryMeta.fileName ||
			'upload.bin';
		const contentType =
			(typeof mediaOptions.contentType === 'string' && mediaOptions.contentType.trim()) ||
			binaryMeta.mimeType ||
			'application/octet-stream';

		const presign = await apiRequest(ctx, baseUrl, 'POST', '/api/v1/media/presign', {
			body: {
				filename,
				content_type: contentType,
				size_bytes: buffer.length,
			},
		});

		const uploadUrl = typeof presign.upload_url === 'string' ? presign.upload_url : '';
		if (!uploadUrl) {
			throw new NodeOperationError(node, 'Media presign response did not include upload_url.', { itemIndex: i });
		}

		const uploaded = await signedUploadPut(ctx, uploadUrl, contentType, buffer);
		const safePresign = { ...presign };
		delete safePresign.upload_url;
		return [
			{
				...safePresign,
				...uploaded,
				filename,
			},
		];
	}

	if (operation === 'importUrl') {
		const mediaUrl = ((ctx.getNodeParameter('mediaUrl', i, '') as string) ?? '').trim();
		if (!mediaUrl) {
			throw new NodeOperationError(node, 'Media URL is required.', { itemIndex: i });
		}
		const res = await apiRequest(ctx, baseUrl, 'POST', '/api/v1/media/import-url', {
			body: { url: mediaUrl },
		});
		return [res];
	}

	if (operation === 'checkCompliance') {
		const mediaId = ((ctx.getNodeParameter('mediaId', i, '') as string) ?? '').trim();
		if (!mediaId) {
			throw new NodeOperationError(node, 'Media ID is required.', { itemIndex: i });
		}
		const providers = parseCsvList(ctx.getNodeParameter('providers', i, '') as string);
		const qs: IDataObject = {};
		if (providers.length > 0) {
			qs.providers = providers.join(',');
		}
		const res = await apiRequest(
			ctx,
			baseUrl,
			'GET',
			`/api/v1/media/${encodeURIComponent(mediaId)}/compliance`,
			{ qs },
		);
		return [res];
	}

	throw new NodeOperationError(node, `Unsupported Media operation: "${operation}".`, { itemIndex: i });
}

async function executeAnalytics(
	ctx: IExecuteFunctions,
	baseUrl: string,
	operation: string,
	i: number,
): Promise<IDataObject[]> {
	const node = ctx.getNode();
	const rawDays = Number(ctx.getNodeParameter('days', i, 30));
	const days = Number.isFinite(rawDays) && rawDays >= 1 ? Math.min(365, Math.floor(rawDays)) : 30;

	if (operation === 'getSummary') {
		const res = await apiRequest(ctx, baseUrl, 'GET', '/api/v1/analytics/summary', { qs: { days } });
		return [res];
	}

	if (operation === 'refresh') {
		const res = await apiRequest(ctx, baseUrl, 'POST', '/api/v1/analytics/refresh', { qs: { days } });
		return [res];
	}

	throw new NodeOperationError(node, `Unsupported Analytics operation: "${operation}".`, { itemIndex: i });
}

export class LeefastPost implements INodeType {
	description: INodeTypeDescription = {
		displayName: 'Leefast Post',
		name: 'leefastPost',
		icon: 'file:leefastPost.svg',
		group: ['transform'],
		version: 1,
		subtitle: '={{$parameter["operation"] + ": " + $parameter["resource"]}}',
		description:
			'Draft-first multi-platform social publishing, preflight linting, media compliance, anti-ban scheduling, and analytics via Leefast Post',
		defaults: {
			name: 'Leefast Post',
		},
		usableAsTool: true,
		inputs: [NodeConnectionTypes.Main],
		outputs: [NodeConnectionTypes.Main],
		credentials: [
			{
				name: CREDENTIAL_NAME,
				required: true,
			},
		],
		properties: [
			{
				displayName: 'Resource',
				name: 'resource',
				type: 'options',
				noDataExpression: true,
				options: [
					{
						name: 'Post',
						value: 'post',
					},
					{
						name: 'Channel',
						value: 'channel',
					},
					{
						name: 'Media',
						value: 'media',
					},
					{
						name: 'Analytics',
						value: 'analytics',
					},
				],
				default: 'post',
			},

			// --- Post Operations ---
			{
				displayName: 'Operation',
				name: 'operation',
				type: 'options',
				noDataExpression: true,
				displayOptions: {
					show: {
						resource: ['post'],
					},
				},
				options: [
					{
						name: 'Create Draft',
						value: 'createDraft',
						description: 'Create a draft awaiting 10-second human approval (default anti-hallucination mode)',
						action: 'Create a draft post',
					},
					{
						name: 'Schedule Post',
						value: 'schedule',
						description: 'Schedule a post with positive-only anti-ban jitter (+0..300s) or Exact Launch Mode',
						action: 'Schedule a post',
					},
					{
						name: 'Publish Now',
						value: 'publishNow',
						description: 'Queue a post for immediate publishing (requires post:publish scope)',
						action: 'Publish a post immediately',
					},
					{
						name: 'Dry-Run Validate',
						value: 'dryRun',
						description: 'Zero-side-effect preflight lint for limits, duplicates, shorteners, and TikTok rules',
						action: 'Validate a post with dry-run',
					},
					{
						name: 'Get Status',
						value: 'get',
						description: 'Get delivery status, per-channel targets, and approval URL for a post',
						action: 'Get post status',
					},
					{
						name: 'List Posts',
						value: 'list',
						description: 'List workspace posts filtered by status, channel, or date range',
						action: 'List posts',
					},
					{
						name: 'Retry Failed Targets',
						value: 'retryFailed',
						description: 'Retry only failed channels or resume thread checkpoints without duplicates',
						action: 'Retry failed targets',
					},
				],
				default: 'createDraft',
			},

			// --- Channel Operations ---
			{
				displayName: 'Operation',
				name: 'operation',
				type: 'options',
				noDataExpression: true,
				displayOptions: {
					show: {
						resource: ['channel'],
					},
				},
				options: [
					{
						name: 'List Connected Channels',
						value: 'list',
						description: 'List connected social channels (every workspace includes @sandbox-preview)',
						action: 'List connected channels',
					},
					{
						name: 'Get TikTok Creator Info',
						value: 'getTikTokCreatorInfo',
						description: 'Fetch TikTok creator_info compliance constraints for a connected TikTok channel',
						action: 'Get TikTok creator info',
					},
				],
				default: 'list',
			},

			// --- Media Operations ---
			{
				displayName: 'Operation',
				name: 'operation',
				type: 'options',
				noDataExpression: true,
				displayOptions: {
					show: {
						resource: ['media'],
					},
				},
				options: [
					{
						name: 'Upload Binary Media',
						value: 'upload',
						description: 'Presign and upload a binary image or video file to Leefast Post media storage',
						action: 'Upload binary media',
					},
					{
						name: 'Attach Media URL',
						value: 'importUrl',
						description: 'Import an image or video from a public URL into workspace media storage',
						action: 'Attach media from URL',
					},
					{
						name: 'Check Media Compliance',
						value: 'checkCompliance',
						description: 'Verify media dimensions, codec, duration, and size against target providers',
						action: 'Check media compliance',
					},
				],
				default: 'upload',
			},

			// --- Analytics Operations ---
			{
				displayName: 'Operation',
				name: 'operation',
				type: 'options',
				noDataExpression: true,
				displayOptions: {
					show: {
						resource: ['analytics'],
					},
				},
				options: [
					{
						name: 'Get Post Engagement & Recap',
						value: 'getSummary',
						description: 'Fetch aggregate impressions, engagement rate, and top/worst performing posts',
						action: 'Get post engagement and recap',
					},
					{
						name: 'Refresh Analytics',
						value: 'refresh',
						description: 'Trigger an upstream engagement refresh (subject to 15-minute cooldown) and return summary',
						action: 'Refresh post analytics',
					},
				],
				default: 'getSummary',
			},

			// --- Post: Create Draft / Schedule / Publish Now fields ---
			{
				displayName: 'Draft Mode',
				name: 'draftMode',
				type: 'options',
				displayOptions: {
					show: {
						resource: ['post'],
						operation: ['createDraft'],
					},
				},
				options: [
					{
						name: 'Draft Awaiting Approval (Human 10s Review)',
						value: 'draft_awaiting_approval',
					},
					{
						name: 'Saved Draft',
						value: 'draft',
					},
				],
				default: 'draft_awaiting_approval',
				description:
					'Default draft_awaiting_approval returns approval_url with is_published: false so automated workflows never publish unreviewed copy.',
			},
			{
				displayName: 'Channel IDs',
				name: 'channelIds',
				type: 'string',
				required: true,
				displayOptions: {
					show: {
						resource: ['post'],
						operation: ['createDraft', 'schedule', 'publishNow'],
					},
				},
				default: '',
				placeholder: 'chn_01abc...,chn_02def...',
				description: 'Comma-separated target channel IDs from Channel -> List Connected Channels.',
			},
			{
				displayName: 'Content',
				name: 'content',
				type: 'string',
				typeOptions: {
					rows: 4,
				},
				displayOptions: {
					show: {
						resource: ['post'],
						operation: ['createDraft', 'schedule', 'publishNow', 'dryRun'],
					},
				},
				default: '',
				description: 'Post text content (master_content).',
			},
			{
				displayName: 'Scheduled At (RFC3339 / ISO-8601)',
				name: 'scheduledAt',
				type: 'dateTime',
				required: true,
				displayOptions: {
					show: {
						resource: ['post'],
						operation: ['schedule'],
					},
				},
				default: '',
				description: 'Target publish timestamp (normalized to UTC RFC3339).',
			},
			{
				displayName: 'Exact Launch Mode',
				name: 'exactLaunchMode',
				type: 'boolean',
				displayOptions: {
					show: {
						resource: ['post'],
						operation: ['schedule'],
					},
				},
				default: false,
				description:
					'Whether to bypass the default +0..300s positive-only anti-ban jitter and fire at the exact scheduled timestamp.',
			},
			{
				displayName: 'Channel ID (Optional)',
				name: 'channelId',
				type: 'string',
				displayOptions: {
					show: {
						resource: ['post'],
						operation: ['dryRun'],
					},
				},
				default: '',
				placeholder: 'chn_01abc...',
				description: 'Optional channel ID to include 7-day >85% duplicate similarity checks.',
			},
			{
				displayName: 'Additional Fields',
				name: 'additionalFields',
				type: 'collection',
				placeholder: 'Add Field',
				default: {},
				displayOptions: {
					show: {
						resource: ['post'],
						operation: ['createDraft', 'schedule', 'publishNow', 'dryRun'],
					},
				},
				options: [
					{
						displayName: 'First Comment',
						name: 'firstComment',
						type: 'string',
						default: '',
						description: 'Optional first reply/comment (useful for moving links out of the main post).',
					},
					{
						displayName: 'Idempotency Key',
						name: 'idempotencyKey',
						type: 'string',
						default: '',
						description: 'Optional Idempotency-Key header to prevent duplicate post creation on retries.',
					},
					{
						displayName: 'Media IDs',
						name: 'mediaIds',
						type: 'string',
						default: '',
						placeholder: 'med_01abc...,med_02def...',
						description: 'Comma-separated media_id values returned by Media -> Upload or Attach Media URL.',
					},
					{
						displayName: 'Platform Metadata (JSON)',
						name: 'platformMeta',
						type: 'json',
						default: '',
						description:
							'Optional JSON object for platform-specific options such as TikTok Direct Post compliance fields.',
					},
					{
						displayName: 'Sync State',
						name: 'syncState',
						type: 'options',
						options: [
							{ name: 'Synced', value: 'synced' },
							{ name: 'Custom', value: 'custom' },
						],
						default: 'synced',
						description: 'Channel copy sync state (synced tracks master_content; custom locks target edits).',
					},
					{
						displayName: 'Thread Segments',
						name: 'threadSegments',
						type: 'string',
						typeOptions: {
							rows: 3,
						},
						default: '',
						description: 'Optional thread segments separated by a line containing ---, or a JSON array of strings.',
					},
				],
			},

			// --- Post: Get / Retry Failed ---
			{
				displayName: 'Post ID',
				name: 'postId',
				type: 'string',
				required: true,
				displayOptions: {
					show: {
						resource: ['post'],
						operation: ['get', 'retryFailed'],
					},
				},
				default: '',
				placeholder: 'pst_01abc...',
			},

			// --- Post: List Filters ---
			{
				displayName: 'Filters',
				name: 'filters',
				type: 'collection',
				placeholder: 'Add Filter',
				default: {},
				displayOptions: {
					show: {
						resource: ['post'],
						operation: ['list'],
					},
				},
				options: [
					{
						displayName: 'Status',
						name: 'status',
						type: 'options',
						options: [
							{ name: 'Draft', value: 'draft' },
							{ name: 'Draft Awaiting Approval', value: 'draft_awaiting_approval' },
							{ name: 'Needs Creator Consent', value: 'needs_creator_consent' },
							{ name: 'Scheduled', value: 'scheduled' },
							{ name: 'Publishing', value: 'publishing' },
							{ name: 'Published', value: 'published' },
							{ name: 'Partially Failed', value: 'partially_failed' },
							{ name: 'Failed', value: 'failed' },
						],
						default: 'scheduled',
					},
					{
						displayName: 'Channel ID',
						name: 'channelId',
						type: 'string',
						default: '',
					},
					{
						displayName: 'From (RFC3339)',
						name: 'from',
						type: 'string',
						default: '',
						placeholder: '2026-12-01T00:00:00Z',
					},
					{
						displayName: 'To (RFC3339)',
						name: 'to',
						type: 'string',
						default: '',
						placeholder: '2026-12-31T23:59:59Z',
					},
				],
			},

			// --- Channel Options ---
			{
				displayName: 'Options',
				name: 'channelOptions',
				type: 'collection',
				placeholder: 'Add Option',
				default: {},
				displayOptions: {
					show: {
						resource: ['channel'],
						operation: ['list'],
					},
				},
				options: [
					{
						displayName: 'Include Provider Catalog',
						name: 'includeCatalog',
						type: 'boolean',
						default: false,
						description: 'Whether to return the full { channels, catalog } envelope instead of emitting one item per connected channel.',
					},
				],
			},
			{
				displayName: 'Channel ID',
				name: 'channelId',
				type: 'string',
				required: true,
				displayOptions: {
					show: {
						resource: ['channel'],
						operation: ['getTikTokCreatorInfo'],
					},
				},
				default: '',
				placeholder: 'chn_01abc...',
			},

			// --- Media Fields ---
			{
				displayName: 'Input Binary Field',
				name: 'binaryPropertyName',
				type: 'string',
				required: true,
				displayOptions: {
					show: {
						resource: ['media'],
						operation: ['upload'],
					},
				},
				default: 'data',
				description: 'Name of the binary property containing the image or video file to upload.',
			},
			{
				displayName: 'Options',
				name: 'mediaOptions',
				type: 'collection',
				placeholder: 'Add Option',
				default: {},
				displayOptions: {
					show: {
						resource: ['media'],
						operation: ['upload'],
					},
				},
				options: [
					{
						displayName: 'Filename Override',
						name: 'filename',
						type: 'string',
						default: '',
					},
					{
						displayName: 'Content-Type Override',
						name: 'contentType',
						type: 'string',
						default: '',
						placeholder: 'image/png',
					},
				],
			},
			{
				displayName: 'Media URL',
				name: 'mediaUrl',
				type: 'string',
				required: true,
				displayOptions: {
					show: {
						resource: ['media'],
						operation: ['importUrl'],
					},
				},
				default: '',
				placeholder: 'https://example.com/launch-card.png',
				description: 'Public image or video URL to stream into Leefast Post workspace media storage.',
			},
			{
				displayName: 'Media ID',
				name: 'mediaId',
				type: 'string',
				required: true,
				displayOptions: {
					show: {
						resource: ['media'],
						operation: ['checkCompliance'],
					},
				},
				default: '',
				placeholder: 'med_01abc...',
			},
			{
				displayName: 'Providers',
				name: 'providers',
				type: 'string',
				displayOptions: {
					show: {
						resource: ['media'],
						operation: ['checkCompliance'],
					},
				},
				default: 'x_byok,bluesky,tiktok',
				description: 'Comma-separated provider keys to check media compatibility against.',
			},

			// --- Analytics Fields ---
			{
				displayName: 'Lookback Days',
				name: 'days',
				type: 'number',
				typeOptions: {
					minValue: 1,
					maxValue: 365,
				},
				displayOptions: {
					show: {
						resource: ['analytics'],
						operation: ['getSummary', 'refresh'],
					},
				},
				default: 30,
				description: 'Number of days to summarize (1-365).',
			},
		],
	};

	async execute(this: IExecuteFunctions): Promise<INodeExecutionData[][]> {
		const items = this.getInputData();
		const returnData: INodeExecutionData[] = [];
		const credentials = await this.getCredentials(CREDENTIAL_NAME);
		const baseUrl = normalizeBaseUrl(credentials?.baseUrl);

		for (let i = 0; i < items.length; i++) {
			try {
				const resource = this.getNodeParameter('resource', i) as string;
				const operation = this.getNodeParameter('operation', i) as string;

				let results: IDataObject[] = [];
				if (resource === 'post') {
					results = await executePost(this, baseUrl, operation, i);
				} else if (resource === 'channel') {
					results = await executeChannel(this, baseUrl, operation, i);
				} else if (resource === 'media') {
					results = await executeMedia(this, baseUrl, operation, i);
				} else if (resource === 'analytics') {
					results = await executeAnalytics(this, baseUrl, operation, i);
				} else {
					throw new NodeOperationError(this.getNode(), `Unsupported resource: "${resource}".`, { itemIndex: i });
				}

				for (const itemJson of results) {
					returnData.push({
						json: itemJson,
						pairedItem: { item: i },
					});
				}
			} catch (error) {
				const rawMessage = error instanceof Error ? error.message : String(error);
				const safeMessage = redactSecrets(rawMessage);
				if (error instanceof Error) {
					error.message = safeMessage;
				}
				if (this.continueOnFail()) {
					returnData.push({
						json: {
							error: safeMessage,
						},
						pairedItem: { item: i },
					});
					continue;
				}
				if (error instanceof NodeOperationError || error instanceof NodeApiError) {
					throw error;
				}
				throw new NodeApiError(this.getNode(), error as JsonObject, { itemIndex: i });
			}
		}

		return [returnData];
	}
}
