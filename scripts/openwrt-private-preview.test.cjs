const assert = require('node:assert/strict');
const { execFileSync } = require('node:child_process');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const { test } = require('node:test');
const { runInNewContext } = require('node:vm');

const apps = join(__dirname, '../apps/openwrt');
const resources = join(apps, 'luci-app-sailvia/htdocs/luci-static/resources');

function load(relative, globals) {
	const file = join(resources, relative);
	return runInNewContext('(function () {\n' + readFileSync(file, 'utf8') + '\n})()', globals, { filename: file });
}

test('LuCI sends the token for the displayed private plan through the declared apply RPC', async () => {
	const calls = [];
	const workspace = load('view/sailvia/workspace.js', {
		w: {}, overview: {}, subscriptions: {}, rules: {}, connections: {}, settings: {},
		view: { extend: x => x },
		rpc: { declare: spec => (...args) => {
			calls.push({ method: spec.method, params: Object.fromEntries(Array.from(spec.params, (key, i) => [key, args[i]])) });
			return Promise.resolve({ ok: true });
		} }
	});
	const status = { revision: 8, settings: {}, captureAvailable: true };
	let pending;
	const app = { status, hosts: {}, perform: (method, args) => { pending = workspace.request(method, args); } };
	const proposed = { device: '192.0.2.28', tailscale: true, default: 'direct' };
	const privatePlan = { sources: ['192.0.2.28/32'], peers: ['100.80.20.5/32'] };
	// Invoke the button produced by the real confirmation renderer.
	const actions = [];
	const renderer = load('sailvia/settings.js', {
		baseclass: { extend: x => x },
		w: { btn: (label, click) => {
			if (label === '确认启用') actions.push(click);
			return {};
		}, box() {}, el() {}, notice() {}, badge() {}, stamp() {}, modal() {} },
		rules: { changeRows: () => [], exitName: () => 'direct' }
	});
	renderer.confirm(app, { current: status, proposed, privatePlan, revision: 9, privateToken: 'preview-a' });
	renderer.confirm(app, { current: status, proposed, privatePlan: { ...privatePlan, peers: ['100.80.20.6/32'] }, revision: 9, privateToken: 'preview-b' });
	const ordinary = { device: proposed.device, default: 'direct' };
	renderer.confirm(app, { current: status, proposed: ordinary, revision: 9 });
	assert.equal(actions.length, 3);
	for (const confirm of actions) {
		confirm();
		await pending;
	}
	assert.deepEqual(calls, [
		{ method: 'apply', params: { revision: 8, settings: proposed, token: 'preview-a' } },
		{ method: 'apply', params: { revision: 8, settings: proposed, token: 'preview-b' } },
		{ method: 'apply', params: { revision: 8, settings: ordinary, token: '' } }
	]);

	const rpcd = join(apps, 'sailvia/files/usr/libexec/rpcd/sailvia');
	assert.deepEqual(JSON.parse(execFileSync('/bin/sh', [rpcd, 'list'], { encoding: 'utf8' })).apply,
		{ revision: 0, settings: {}, token: '' });
});
