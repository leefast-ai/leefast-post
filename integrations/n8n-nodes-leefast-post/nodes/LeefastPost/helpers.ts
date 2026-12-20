import type { IDataObject, IExecuteFunctions, IHttpRequestMethods, IHttpRequestOptions } from 'n8n-workflow';
import { NodeOperationError } from 'n8n-workflow';

export const CREDENTIAL_NAME = 'leefastPostApi';

export interface PostTargetInput {
	channel_id: string;
	sync_state: 'synced' | 'custom';
	content: string;
	thread_segments?: string[];
	first_comment?: string;
	platform_meta?: IDataObject;
}

export function normalizeBaseUrl(raw: unknown): string {
	const value = typeof raw === 'string' ? raw.trim().replace(/\/+$/, '') : '';
	if (!value) {
		return 'https://post.leefast.com';
	}
	return value;
}

export function parseCsvList(raw: unknown): string[] {
	if (Array.isArray(raw)) {
		return raw
			.map((item) => (typeof item === 'string' ? item.trim() : ''))
			.filter((item) => item.length > 0);
	}
	if (typeof raw !== 'string') {
		return [];
	}
	return raw
		.split(',')
		.map((part) => part.trim())
		.filter((part) => part.length > 0);
}

export function parseThreadSegments(
	raw: unknown,
	node: ReturnType<IExecuteFunctions['getNode']>,
	itemIndex: number,
): string[] | undefined {
	if (Array.isArray(raw)) {
		const cleaned = raw
			.map((item) => (typeof item === 'string' ? item.trim() : ''))
			.filter((item) => item.length > 0);
		return cleaned.length > 0 ? cleaned : undefined;
	}
	if (typeof raw !== 'string') {
		return undefined;
	}
	const trimmed = raw.trim();
	if (!trimmed) {
		return undefined;
	}
	if (trimmed.startsWith('[')) {
		let parsed: unknown;
		try {
			parsed = JSON.parse(trimmed);
		} catch (err) {
			throw new NodeOperationError(
				node,
				`Thread Segments JSON is invalid: ${err instanceof Error ? err.message : String(err)}`,
				{ itemIndex },
			);
		}
		if (!Array.isArray(parsed)) {
			throw new NodeOperationError(node, 'Thread Segments JSON must be an array of strings.', { itemIndex });
		}
		const cleaned = parsed
			.map((item) => (typeof item === 'string' ? item.trim() : ''))
			.filter((item) => item.length > 0);
		return cleaned.length > 0 ? cleaned : undefined;
	}
	const split = trimmed
		.split(/\n\s*---\s*\n/)
		.map((seg) => seg.trim())
		.filter((seg) => seg.length > 0);
	return split.length > 0 ? split : undefined;
}

export function parseJsonObject(raw: unknown, fieldName: string, node: ReturnType<IExecuteFunctions['getNode']>, itemIndex: number): IDataObject | undefined {
	if (raw === undefined || raw === null || raw === '') {
		return undefined;
	}
	if (typeof raw === 'object' && !Array.isArray(raw)) {
		return raw as IDataObject;
	}
	if (typeof raw !== 'string') {
		throw new NodeOperationError(node, `${fieldName} must be a JSON object.`, { itemIndex });
	}
	const trimmed = raw.trim();
	if (!trimmed) {
		return undefined;
	}
	let parsed: unknown;
	try {
		parsed = JSON.parse(trimmed);
	} catch (err) {
		throw new NodeOperationError(
			node,
			`Invalid JSON in ${fieldName}: ${err instanceof Error ? err.message : String(err)}`,
			{ itemIndex },
		);
	}
	if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
		throw new NodeOperationError(node, `${fieldName} must be a JSON object.`, { itemIndex });
	}
	return parsed as IDataObject;
}

export function normalizeRfc3339(raw: unknown, node: ReturnType<IExecuteFunctions['getNode']>, itemIndex: number): string {
	const value = typeof raw === 'string' ? raw.trim() : '';
	if (!value) {
		throw new NodeOperationError(node, 'Scheduled At is required and must be a valid date/time.', { itemIndex });
	}
	const ms = Date.parse(value);
	if (Number.isNaN(ms)) {
		throw new NodeOperationError(node, `Invalid Scheduled At date/time: "${value}".`, { itemIndex });
	}
	return new Date(ms).toISOString();
}

export function buildTargets(
	channelIds: string[],
	content: string,
	syncState: 'synced' | 'custom',
	firstComment?: string,
	threadSegments?: string[],
	platformMeta?: IDataObject,
): PostTargetInput[] {
	return channelIds.map((channelId) => {
		const target: PostTargetInput = {
			channel_id: channelId,
			sync_state: syncState,
			content,
		};
		if (threadSegments && threadSegments.length > 0) {
			target.thread_segments = threadSegments;
		}
		if (firstComment) {
			target.first_comment = firstComment;
		}
		if (platformMeta && Object.keys(platformMeta).length > 0) {
			target.platform_meta = platformMeta;
		}
		return target;
	});
}

export async function apiRequest(
	ctx: IExecuteFunctions,
	baseUrl: string,
	method: IHttpRequestMethods,
	path: string,
	options: {
		body?: IDataObject;
		qs?: IDataObject;
		headers?: IDataObject;
	} = {},
): Promise<IDataObject> {
	const reqOptions: IHttpRequestOptions = {
		method,
		url: `${baseUrl}${path}`,
		json: true,
		headers: {
			Accept: 'application/json',
			...(options.headers ?? {}),
		},
	};
	if (options.body !== undefined) {
		reqOptions.body = options.body;
	}
	if (options.qs !== undefined && Object.keys(options.qs).length > 0) {
		reqOptions.qs = options.qs;
	}
	const res = (await ctx.helpers.httpRequestWithAuthentication.call(ctx, CREDENTIAL_NAME, reqOptions)) as unknown;
	if (!res || typeof res !== 'object') {
		return { result: res } as IDataObject;
	}
	return res as IDataObject;
}

export async function signedUploadPut(
	ctx: IExecuteFunctions,
	uploadUrl: string,
	contentType: string,
	buffer: Buffer,
): Promise<IDataObject> {
	// Never use httpRequestWithAuthentication for signed media upload URLs:
	// the signature authenticates the PUT, and media-post.leefast.com is a distinct origin.
	const reqOptions: IHttpRequestOptions = {
		method: 'PUT',
		url: uploadUrl,
		body: buffer,
		json: false,
		headers: {
			'Content-Type': contentType,
			'Content-Length': String(buffer.length),
		},
	};
	const raw = (await ctx.helpers.httpRequest(reqOptions)) as unknown;
	if (typeof raw === 'string') {
		return JSON.parse(raw) as IDataObject;
	}
	if (raw && typeof raw === 'object') {
		return raw as IDataObject;
	}
	return { ok: true };
}
