import assert from 'node:assert/strict';
import { existsSync, readFileSync } from 'node:fs';
import http from 'node:http';
import { dirname, resolve } from 'node:path';
import { after, before, describe, it } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const __dirname = dirname(fileURLToPath(import.meta.url));
const pkgRoot = resolve(__dirname, '..');

const { LeefastPost, LeefastPostApi } = require('../dist/index.js');

const VALID_API_KEY = 'pst_test_key_0123456789abcdef';

let server;
let baseUrl;
let recordedRequests = [];

function startMockServer() {
	return new Promise((resolvePromise) => {
		server = http.createServer(async (req, res) => {
			const chunks = [];
			for await (const chunk of req) {
				chunks.push(chunk);
			}
			const rawBuffer = Buffer.concat(chunks);
			const parsedUrl = new URL(req.url || '/', 'http://127.0.0.1');

			let jsonBody = null;
			if (
				rawBuffer.length > 0 &&
				(req.headers['content-type'] || '').includes('application/json')
			) {
				jsonBody = JSON.parse(rawBuffer.toString('utf8'));
			}

			recordedRequests.push({
				method: req.method,
				pathname: parsedUrl.pathname,
				searchParams: Object.fromEntries(parsedUrl.searchParams.entries()),
				headers: req.headers,
				rawBuffer,
				jsonBody,
			});

			// Signed media PUT route (no Bearer Authorization expected)
			if (req.method === 'PUT' && parsedUrl.pathname === '/m/med_01test') {
				if (req.headers.authorization) {
					res.writeHead(403, { 'Content-Type': 'application/json' });
					res.end(JSON.stringify({ error: 'signed upload must not carry Authorization header' }));
					return;
				}
				if (parsedUrl.searchParams.get('sig') !== 'testsig') {
					res.writeHead(403, { 'Content-Type': 'application/json' });
					res.end(JSON.stringify({ error: 'invalid signature' }));
					return;
				}
				res.writeHead(200, { 'Content-Type': 'application/json' });
				res.end(
					JSON.stringify({
						media_id: 'med_01test',
						id: 'med_01test',
						status: 'uploaded',
						content_type: req.headers['content-type'] || 'image/png',
						size_bytes: rawBuffer.length,
						width: 1200,
						height: 675,
						duration_ms: 0,
						codec: 'png',
					}),
				);
				return;
			}

			// All /api/v1/* endpoints in this test require Bearer pst_ token
			if (req.headers.authorization !== `Bearer ${VALID_API_KEY}`) {
				res.writeHead(401, { 'Content-Type': 'application/json' });
				res.end(JSON.stringify({ error: 'sign in' }));
				return;
			}

			const sendJson = (status, payload) => {
				res.writeHead(status, { 'Content-Type': 'application/json' });
				res.end(JSON.stringify(payload));
			};

			if (req.method === 'GET' && parsedUrl.pathname === '/api/v1/channels') {
				return sendJson(200, {
					channels: [
						{
							id: 'chn_sandbox',
							provider: 'sandbox',
							status: 'active',
							display_name: '@sandbox-preview',
							handle: '@sandbox-preview',
							auto_publish_mcp: true,
							circuit_open: false,
							min_interval_seconds: 0,
						},
						{
							id: 'chn_bsky',
							provider: 'bluesky',
							status: 'active',
							display_name: 'Alice Bluesky',
							handle: '@alice.bsky.social',
							auto_publish_mcp: false,
							circuit_open: false,
							min_interval_seconds: 0,
						},
					],
					catalog: [{ provider: 'bluesky', name: 'Bluesky', status: 'active', wave: 1, auth_mode: 'app_password' }],
				});
			}

			if (req.method === 'GET' && parsedUrl.pathname === '/api/v1/channels/chn_tiktok/tiktok-creator-info') {
				return sendJson(200, {
					creator_nickname: 'leefast_demo',
					privacy_level_options: ['PUBLIC_TO_EVERYONE', 'MUTUAL_FOLLOW_FRIENDS', 'SELF_ONLY'],
					comment_disabled: false,
					duet_disabled: false,
					stitch_disabled: false,
					max_video_post_duration_sec: 600,
					can_post_more: true,
				});
			}

			if (req.method === 'POST' && parsedUrl.pathname === '/api/v1/media/presign') {
				return sendJson(200, {
					media_id: 'med_01test',
					id: 'med_01test',
					filename: jsonBody.filename,
					status: 'pending_upload',
					content_type: jsonBody.content_type,
					size_bytes: jsonBody.size_bytes,
					upload_url: `${baseUrl}/m/med_01test?purpose=upload&sig=testsig`,
					download_url: `${baseUrl}/m/med_01test?purpose=download&sig=testsig`,
					expires_at: '2026-12-20T00:15:00Z',
				});
			}

			if (req.method === 'POST' && parsedUrl.pathname === '/api/v1/media/import-url') {
				return sendJson(200, {
					media_id: 'med_02url',
					id: 'med_02url',
					filename: 'import',
					status: 'uploaded',
					content_type: 'image/png',
					size_bytes: 2048,
					width: 1200,
					height: 630,
					duration_ms: 0,
					codec: 'png',
				});
			}

			if (req.method === 'GET' && parsedUrl.pathname === '/api/v1/media/med_01test/compliance') {
				return sendJson(200, {
					media_id: 'med_01test',
					status: 'uploaded',
					content_type: 'image/png',
					size_bytes: 2048,
					providers: (parsedUrl.searchParams.get('providers') || '').split(',').filter(Boolean),
					compatible: true,
					issues: [],
					remediation: '',
				});
			}

			if (req.method === 'POST' && parsedUrl.pathname === '/api/v1/posts/dry-run') {
				return sendJson(200, {
					ok: true,
					warnings: [],
					blocking: [],
					x_length: 42,
					bluesky_length: 42,
					x_link_credit: false,
					x_link_note: '',
				});
			}

			if (req.method === 'POST' && parsedUrl.pathname === '/api/v1/posts') {
				const isDraft =
					jsonBody.mode === 'draft' || jsonBody.mode === 'draft_awaiting_approval';
				return sendJson(200, {
					id: 'pst_01created',
					state: jsonBody.mode === 'schedule' ? 'scheduled' : jsonBody.mode,
					status: jsonBody.mode === 'schedule' ? 'scheduled' : jsonBody.mode,
					mode: jsonBody.mode,
					master_content: jsonBody.master_content,
					exact_launch_mode: Boolean(jsonBody.exact_launch_mode),
					scheduled_at: jsonBody.scheduled_at || '',
					media_ids: jsonBody.media_ids || [],
					is_published: false,
					approval_url: isDraft ? `${baseUrl}/app/approve/pst_01created` : '',
					agent_instruction:
						jsonBody.mode === 'draft_awaiting_approval'
							? 'This post is not published. It is waiting for a person to approve it.'
							: '',
					targets: (jsonBody.targets || []).map((t, idx) => ({
						id: `tgt_${idx + 1}`,
						channel_id: t.channel_id,
						sync_state: t.sync_state || 'synced',
						content: t.content,
						thread_segments: t.thread_segments || [],
						first_comment: t.first_comment || '',
						platform_meta: t.platform_meta || {},
						status: jsonBody.mode === 'schedule' ? 'pending' : jsonBody.mode,
					})),
				});
			}

			if (req.method === 'GET' && parsedUrl.pathname === '/api/v1/posts/pst_01created') {
				return sendJson(200, {
					id: 'pst_01created',
					state: 'published',
					status: 'published',
					mode: 'schedule',
					master_content: 'Hello from n8n',
					is_published: true,
					targets: [],
				});
			}

			if (req.method === 'GET' && parsedUrl.pathname === '/api/v1/posts') {
				return sendJson(200, {
					posts: [
						{ id: 'pst_01created', state: 'scheduled', status: 'scheduled', is_published: false },
						{ id: 'pst_02done', state: 'published', status: 'published', is_published: true },
					],
				});
			}

			if (req.method === 'POST' && parsedUrl.pathname === '/api/v1/posts/pst_01created/retry-failed') {
				return sendJson(200, {
					id: 'pst_01created',
					state: 'scheduled',
					status: 'scheduled',
					is_published: false,
					targets: [],
				});
			}

			if (req.method === 'GET' && parsedUrl.pathname === '/api/v1/analytics/summary') {
				return sendJson(200, {
					days: Number(parsedUrl.searchParams.get('days') || '30'),
					total_published: 12,
					success_rate: 100,
					avg_engagement_rate: 4.5,
					total_impressions: 14200,
					top_performing_posts: [{ post_id: 'pst_02done', provider: 'bluesky', impressions: 8200, engagements: 390 }],
					worst_performing_posts: [],
				});
			}

			if (req.method === 'POST' && parsedUrl.pathname === '/api/v1/analytics/refresh') {
				return sendJson(200, {
					refreshed: true,
					cooldown_seconds: 900,
					total_published: 12,
					total_impressions: 14200,
				});
			}

			return sendJson(404, { error: 'not found' });
		});

		server.listen(0, '127.0.0.1', () => {
			const addr = server.address();
			baseUrl = `http://127.0.0.1:${addr.port}`;
			resolvePromise();
		});
	});
}

async function performHttpRequest(opts, authHeader) {
	const urlObj = new URL(opts.url);
	if (opts.qs) {
		for (const [k, v] of Object.entries(opts.qs)) {
			if (v !== undefined && v !== null && v !== '') {
				urlObj.searchParams.set(k, String(v));
			}
		}
	}
	const headers = { ...(opts.headers || {}) };
	if (authHeader) {
		headers.Authorization = authHeader;
	}
	let body;
	if (opts.body !== undefined) {
		if (Buffer.isBuffer(opts.body)) {
			body = opts.body;
		} else {
			body = JSON.stringify(opts.body);
			if (!headers['Content-Type']) {
				headers['Content-Type'] = 'application/json';
			}
		}
	}
	const response = await fetch(urlObj, {
		method: opts.method || 'GET',
		headers,
		body,
	});
	const text = await response.text();
	if (!response.ok) {
		const err = new Error(`HTTP ${response.status}: ${text}`);
		err.httpCode = String(response.status);
		throw err;
	}
	if (opts.json === false) {
		return text;
	}
	return text ? JSON.parse(text) : {};
}

function createExecuteContext({
	params,
	items = [{ json: {} }],
	credentials = { apiKey: VALID_API_KEY, baseUrl },
	continueOnFail = false,
}) {
	return {
		getInputData: () => items,
		getCredentials: async (name) => {
			assert.equal(name, 'leefastPostApi');
			return credentials;
		},
		getNode: () => ({
			id: 'node-1',
			name: 'Leefast Post',
			type: 'n8n-nodes-leefast-post.leefastPost',
			typeVersion: 1,
			position: [0, 0],
			parameters: {},
		}),
		getNodeParameter: (name, _index, fallback) => {
			if (Object.prototype.hasOwnProperty.call(params, name)) {
				return params[name];
			}
			return fallback;
		},
		continueOnFail: () => continueOnFail,
		helpers: {
			httpRequestWithAuthentication: async function (credName, opts) {
				assert.equal(credName, 'leefastPostApi');
				return performHttpRequest(opts, `Bearer ${credentials.apiKey}`);
			},
			httpRequest: async function (opts) {
				return performHttpRequest(opts, undefined);
			},
			assertBinaryData: (itemIndex, propertyName) => {
				const bin = items[itemIndex]?.binary?.[propertyName];
				if (!bin) {
					throw new Error(`Missing binary property "${propertyName}"`);
				}
				return bin;
			},
			getBinaryDataBuffer: async (itemIndex, propertyName) => {
				const bin = items[itemIndex]?.binary?.[propertyName];
				return Buffer.from(bin.data, 'base64');
			},
		},
	};
}

describe('n8n-nodes-leefast-post community node', () => {
	before(async () => {
		await startMockServer();
	});

	after(async () => {
		await new Promise((resolvePromise) => server.close(resolvePromise));
	});

	it('has valid n8n community node package.json and compiled dist artifacts', () => {
		const pkg = JSON.parse(readFileSync(resolve(pkgRoot, 'package.json'), 'utf8'));
		assert.ok(pkg.keywords.includes('n8n-community-node-package'));
		assert.equal(pkg.n8n.n8nNodesApiVersion, 1);
		assert.deepEqual(pkg.files, ['dist', 'README.md', 'LICENSE']);
		assert.ok(pkg.engines?.node);
		for (const rel of [...pkg.n8n.credentials, ...pkg.n8n.nodes]) {
			assert.ok(existsSync(resolve(pkgRoot, rel)), `missing compiled artifact: ${rel}`);
		}
		assert.ok(existsSync(resolve(pkgRoot, 'dist/nodes/LeefastPost/leefastPost.svg')));
	});

	it('verifies LeefastPostApi credential probe against /api/v1/channels (200 valid, 401 invalid)', async () => {
		const cred = new LeefastPostApi();
		assert.equal(cred.name, 'leefastPostApi');
		assert.equal(cred.test.request.url, '/api/v1/channels');
		assert.equal(cred.test.request.method, 'GET');

		const okRes = await fetch(`${baseUrl}${cred.test.request.url}`, {
			method: cred.test.request.method,
			headers: { Authorization: `Bearer ${VALID_API_KEY}` },
		});
		assert.equal(okRes.status, 200);

		const badRes = await fetch(`${baseUrl}${cred.test.request.url}`, {
			method: cred.test.request.method,
			headers: { Authorization: 'Bearer pst_invalid_token' },
		});
		assert.equal(badRes.status, 401);
	});

	it('Channel -> List Connected Channels and Get TikTok Creator Info', async () => {
		recordedRequests = [];
		const node = new LeefastPost();

		const [channelsOut] = await node.execute.call(
			createExecuteContext({
				params: { resource: 'channel', operation: 'list', channelOptions: {} },
			}),
		);
		assert.equal(channelsOut.length, 2);
		assert.equal(channelsOut[0].json.id, 'chn_sandbox');
		assert.equal(channelsOut[1].json.provider, 'bluesky');
		assert.equal(recordedRequests[0].headers.authorization, `Bearer ${VALID_API_KEY}`);

		const [catalogOut] = await node.execute.call(
			createExecuteContext({
				params: { resource: 'channel', operation: 'list', channelOptions: { includeCatalog: true } },
			}),
		);
		assert.equal(catalogOut.length, 1);
		assert.ok(Array.isArray(catalogOut[0].json.catalog));

		const [tiktokOut] = await node.execute.call(
			createExecuteContext({
				params: { resource: 'channel', operation: 'getTikTokCreatorInfo', channelId: 'chn_tiktok' },
			}),
		);
		assert.equal(tiktokOut[0].json.creator_nickname, 'leefast_demo');
	});

	it('Post -> Create Draft defaults to draft_awaiting_approval (is_published: false) with Idempotency-Key', async () => {
		recordedRequests = [];
		const node = new LeefastPost();
		const [out] = await node.execute.call(
			createExecuteContext({
				params: {
					resource: 'post',
					operation: 'createDraft',
					draftMode: 'draft_awaiting_approval',
					channelIds: 'chn_sandbox, chn_bsky',
					content: 'Launching n8n integration today!',
					additionalFields: {
						mediaIds: 'med_01test',
						firstComment: 'https://post.leefast.com',
						threadSegments: 'Part 1\n---\nPart 2',
						idempotencyKey: 'idem-n8n-001',
						platformMeta: '{"privacy_level":"PUBLIC_TO_EVERYONE"}',
					},
				},
			}),
		);

		assert.equal(out.length, 1);
		assert.equal(out[0].json.id, 'pst_01created');
		assert.equal(out[0].json.is_published, false);
		assert.equal(out[0].json.state, 'draft_awaiting_approval');
		assert.match(out[0].json.approval_url, /\/app\/approve\/pst_01created$/);

		const req = recordedRequests[0];
		assert.equal(req.method, 'POST');
		assert.equal(req.pathname, '/api/v1/posts');
		assert.equal(req.headers.authorization, `Bearer ${VALID_API_KEY}`);
		assert.equal(req.headers['idempotency-key'], 'idem-n8n-001');
		assert.equal(req.jsonBody.mode, 'draft_awaiting_approval');
		assert.deepEqual(req.jsonBody.media_ids, ['med_01test']);
		assert.equal(req.jsonBody.targets.length, 2);
		assert.deepEqual(req.jsonBody.targets[0].thread_segments, ['Part 1', 'Part 2']);
		assert.equal(req.jsonBody.targets[0].first_comment, 'https://post.leefast.com');
	});

	it('Post -> Schedule Post, Dry-Run Validate, Get Status, List Posts, and Retry Failed', async () => {
		recordedRequests = [];
		const node = new LeefastPost();

		const [schedOut] = await node.execute.call(
			createExecuteContext({
				params: {
					resource: 'post',
					operation: 'schedule',
					channelIds: 'chn_bsky',
					content: 'Scheduled release update',
					scheduledAt: '2026-12-20T15:00:00Z',
					exactLaunchMode: false,
					additionalFields: {},
				},
			}),
		);
		assert.equal(schedOut[0].json.state, 'scheduled');
		assert.equal(recordedRequests[0].jsonBody.mode, 'schedule');
		assert.equal(recordedRequests[0].jsonBody.exact_launch_mode, false);
		assert.equal(recordedRequests[0].jsonBody.scheduled_at, '2026-12-20T15:00:00.000Z');

		const [dryOut] = await node.execute.call(
			createExecuteContext({
				params: {
					resource: 'post',
					operation: 'dryRun',
					channelId: 'chn_bsky',
					content: 'Checking preflight validation',
					additionalFields: {},
				},
			}),
		);
		assert.equal(dryOut[0].json.ok, true);

		const [getOut] = await node.execute.call(
			createExecuteContext({
				params: { resource: 'post', operation: 'get', postId: 'pst_01created' },
			}),
		);
		assert.equal(getOut[0].json.status, 'published');

		const [listOut] = await node.execute.call(
			createExecuteContext({
				params: {
					resource: 'post',
					operation: 'list',
					filters: { status: 'scheduled', channelId: 'chn_bsky' },
				},
			}),
		);
		assert.equal(listOut.length, 2);
		const listReq = recordedRequests.find((r) => r.method === 'GET' && r.pathname === '/api/v1/posts');
		assert.equal(listReq.searchParams.status, 'scheduled');
		assert.equal(listReq.searchParams.channel_id, 'chn_bsky');

		const [retryOut] = await node.execute.call(
			createExecuteContext({
				params: { resource: 'post', operation: 'retryFailed', postId: 'pst_01created' },
			}),
		);
		assert.equal(retryOut[0].json.id, 'pst_01created');
	});

	it('Media -> Upload Binary Media (presign + unauthenticated signed PUT), Attach Media URL, and Check Compliance', async () => {
		recordedRequests = [];
		const node = new LeefastPost();
		const pngPayload = Buffer.from('89504e470d0a1a0a0000000d49484452', 'hex');

		const [uploadOut] = await node.execute.call(
			createExecuteContext({
				params: { resource: 'media', operation: 'upload', binaryPropertyName: 'data', mediaOptions: {} },
				items: [
					{
						json: {},
						binary: {
							data: {
								data: pngPayload.toString('base64'),
								fileName: 'launch.png',
								mimeType: 'image/png',
							},
						},
					},
				],
			}),
		);
		assert.equal(uploadOut[0].json.media_id, 'med_01test');
		assert.equal(uploadOut[0].json.status, 'uploaded');
		assert.equal(uploadOut[0].json.upload_url, undefined);
		assert.equal(recordedRequests[0].pathname, '/api/v1/media/presign');
		assert.equal(recordedRequests[0].headers.authorization, `Bearer ${VALID_API_KEY}`);
		assert.equal(recordedRequests[1].method, 'PUT');
		assert.equal(recordedRequests[1].pathname, '/m/med_01test');
		assert.equal(recordedRequests[1].headers.authorization, undefined);
		assert.deepEqual(recordedRequests[1].rawBuffer, pngPayload);

		const [importOut] = await node.execute.call(
			createExecuteContext({
				params: {
					resource: 'media',
					operation: 'importUrl',
					mediaUrl: 'https://example.com/launch.png',
				},
			}),
		);
		assert.equal(importOut[0].json.media_id, 'med_02url');

		const [complianceOut] = await node.execute.call(
			createExecuteContext({
				params: {
					resource: 'media',
					operation: 'checkCompliance',
					mediaId: 'med_01test',
					providers: 'x_byok, bluesky, tiktok',
				},
			}),
		);
		assert.equal(complianceOut[0].json.compatible, true);
		assert.deepEqual(complianceOut[0].json.providers, ['x_byok', 'bluesky', 'tiktok']);
	});

	it('Analytics -> Get Post Engagement & Recap and Refresh Analytics', async () => {
		recordedRequests = [];
		const node = new LeefastPost();

		const [summaryOut] = await node.execute.call(
			createExecuteContext({
				params: { resource: 'analytics', operation: 'getSummary', days: 14 },
			}),
		);
		assert.equal(summaryOut[0].json.days, 14);
		assert.equal(summaryOut[0].json.total_impressions, 14200);
		assert.equal(recordedRequests[0].pathname, '/api/v1/analytics/summary');
		assert.equal(recordedRequests[0].searchParams.days, '14');

		const [refreshOut] = await node.execute.call(
			createExecuteContext({
				params: { resource: 'analytics', operation: 'refresh', days: 30 },
			}),
		);
		assert.equal(refreshOut[0].json.refreshed, true);
		assert.equal(recordedRequests[1].method, 'POST');
		assert.equal(recordedRequests[1].pathname, '/api/v1/analytics/refresh');
	});

	it('propagates 401 API errors cleanly and supports continueOnFail', async () => {
		const node = new LeefastPost();
		await assert.rejects(
			() =>
				node.execute.call(
					createExecuteContext({
						params: { resource: 'channel', operation: 'list', channelOptions: {} },
						credentials: { apiKey: 'pst_wrong', baseUrl },
					}),
				),
			(err) => err.httpCode === '401' && /Authorization failed/i.test(err.message),
		);

		const [failOut] = await node.execute.call(
			createExecuteContext({
				params: { resource: 'channel', operation: 'list', channelOptions: {} },
				credentials: { apiKey: 'pst_wrong', baseUrl },
				continueOnFail: true,
			}),
		);
		assert.equal(failOut.length, 1);
		assert.match(failOut[0].json.error, /401/);
	});
});
