const test = require('node:test');
const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { execFileSync } = require('node:child_process');
const { join } = require('node:path');

const root = join(__dirname, '..', 'apps', 'openwrt');
const luci = join(root, 'luci-app-sailvia');
const methods = ['localDNSList', 'localDNSApply', 'localDNSProbe', 'localDNSImportPreview', 'localDNSReplay'];

// This checks the registered methods and policy, not a live rpcd session.
test('new methods are registered only in the existing Sailvia write ACL', () => {
	const acl = JSON.parse(readFileSync(join(luci, 'root/usr/share/rpcd/acl.d/luci-app-sailvia.json')));
	assert.deepEqual(Object.keys(acl), ['luci-app-sailvia']);
	const { read, write } = acl['luci-app-sailvia'];
	assert.deepEqual(read.ubus.sailvia, ['status', 'diagnostics', 'connections']);
	assert.deepEqual(write.ubus.sailvia.filter(n => !methods.includes(n)),
		['editFeed', 'removeFeed', 'saveDraft', 'inspect', 'import', 'refresh', 'preview', 'apply', 'disable', 'rollback', 'select']);
	const rpc = JSON.parse(execFileSync('/bin/sh', [join(root, 'sailvia/files/usr/libexec/rpcd/sailvia'), 'list']));
	for (const method of methods) {
		assert.ok(write.ubus.sailvia.includes(method));
		assert.ok(Object.hasOwn(rpc, method));
	}
	assert.deepEqual(rpc.localDNSApply, { change: {} });
	assert.deepEqual(rpc.localDNSProbe, { check: {} });
	assert.deepEqual(rpc.localDNSImportPreview, { migration: {} });
});

class Element {
	constructor(tag, attrs = {}, ...children) {
		this.tag = tag;
		this.attrs = attrs;
		this.value = attrs.value || '';
		this.replaceChildren(...children);
	}
	get textContent() { return this.children.map(c => c instanceof Element ? c.textContent : c).join(''); }
	set textContent(value) { this.children = [value]; }
	get childElementCount() { return this.children.filter(c => c instanceof Element).length; }
	replaceChildren(...children) { this.children = children.flat(Infinity).filter(c => c !== false && c != null); }
	append(...children) { this.children.push(...children); }
	find(predicate) {
		if (predicate(this)) return this;
		for (const child of this.children) {
			if (!(child instanceof Element)) continue;
			const result = child.find(predicate);
			if (result) return result;
		}
	}
}

const el = (tag, attrs, ...children) => new Element(tag, attrs, children);
const widgets = {
	el, box: (className, ...children) => el('div', { className }, children),
	btn: (text, click) => el('button', { click }, text), title: text => el('h3', {}, text), badge: text => el('span', {}, text),
	notice: (_kind, text, description) => el('p', {}, text, description), field: (text, node) => el('label', {}, text, node),
	select: (_options, value, change, label) => el('select', { value, change, 'aria-label': label })
};
const source = readFileSync(join(luci, 'htdocs/luci-static/resources/sailvia/localdns.js'), 'utf8');
const { panel } = new Function('baseclass', 'w', source)({ extend: v => v }, widgets);
const button = (card, text) => card.find(n => n.tag === 'button' && n.textContent === text);
const field = (card, label) => card.find(n => n.attrs['aria-label'] === label);

test('LuCI shows no management controls in read-only and locked builds', () => {
	for (const state of [{ canWrite: false, status: {} }, { canWrite: true, status: { captureAvailable: false } }]) {
		assert.equal(button(panel(state), '读取记录'), undefined);
	}
});

test('editor previews a paste without saving, guards revision, and disables independently', async () => {
	const calls = [];
	const original = { name: 'svc.fixture.test', ipv4: '192.168.1.30', note: 'private test', enabled: true };
	const imported = { name: 'new.fixture.test', ipv4: '192.168.1.31', enabled: false };
	const app = { canWrite: true, status: { captureAvailable: true, revision: 99 }, request: async (method, args) => {
		calls.push({ method, args });
		if (method === 'localDNSList') return { available: true, running: true, enabled: true, records: [original], revision: 5 };
		if (method === 'localDNSImportPreview') return [original, imported];
		if (method === 'localDNSReplay') return { available: true, running: true, enabled: true, records: [], revision: 6 };
		if (method === 'localDNSApply') return { available: true, running: false, enabled: false, records: args[0].records, revision: 6 };
		throw new Error('unexpected fixture request');
	} };
	const card = panel(app);
	assert.equal(calls.length, 0);
	await button(card, '读取记录').attrs.click();
	assert.match(card.textContent, /未接入 LAN 接管/);
	field(card, '导入记录').attrs.input({ target: { value: 'new.fixture.test=192.168.1.31' } });
	await button(card, '预检并加入草稿').attrs.click();
	assert.equal(calls.at(-1).method, 'localDNSImportPreview');
	assert.equal(calls.at(-1).args[0].revision, 5);
	assert.ok(app.localDNSDraft.dirty);
	assert.deepEqual(app.localDNSDraft.records, [original, imported]);
	await button(card, '重试解析器').attrs.click();
	assert.equal(app.localDNSDraft.current.revision, 5, 'a retry must not silently rebase a stale draft');
	assert.match(card.textContent, /记录已变更/);
	await button(card, '停用解析器 · 保留已保存记录').attrs.click();
	assert.deepEqual(calls.at(-1), { method: 'localDNSApply', args: [{ revision: 5, enabled: false, records: [original] }] });
	assert.equal(app.status.revision, 99);
	assert.match(card.textContent, /已停用/);
});

test('editor distinguishes attached capture from whether records are enabled', async () => {
	const card = panel({ canWrite: true, status: {}, request: async () => ({
		available: true, captured: true, running: false, enabled: false, records: [], revision: 2
	}) });
	await button(card, '读取记录').attrs.click();
	assert.match(card.textContent, /已接入所选 IPv4 客户端/);
	assert.match(card.textContent, /已停用/);
});
