#!/usr/bin/env node
'use strict';

// Install Playwright and Chromium, then run:
// node scripts/openwrt-ui-smoke.cjs /path/to/extracted/firmware/www
// CHROMIUM_PATH can select an existing browser executable.
const assert = require('node:assert/strict');
const fs = require('node:fs/promises');
const path = require('node:path');
const { chromium } = require('playwright');

const firmware = process.argv[2] && path.resolve(process.argv[2]);
if (!firmware) throw new Error('Pass the www directory of an extracted Argon LuCI firmware image.');

const packagePath = path.resolve(__dirname, '../apps/openwrt/luci-app-sailvia');
const menu = require(path.join(packagePath, 'root/usr/share/luci/menu.d/luci-app-sailvia.json'));
const [entry, spec] = Object.entries(menu)[0];
const origin = 'http://sailvia.test';
const routePath = '/cgi-bin/luci/' + entry;
const resource = '/luci-static/resources';
const media = '/luci-static/argon';
const timestamp = '2026-06-10T08:09:00Z';
const nodeName = 'Test egress';

function frame(readonly) {
	const env = {
		media, resource, documentroot: '/www', scriptname: '/cgi-bin/luci',
		requestpath: entry.split('/'), nodespec: { satisfied: true, readonly },
		ubuspath: '/ubus/', pollinterval: 2, sessionid: '00000000000000000000000000000000'
	};
	// Mirrors view.htm's native loader. Only the server-rendered document and RPC replies are fixtures.
	return '<!doctype html><html lang="zh"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">' +
		'<link rel="stylesheet" href="' + media + '/css/cascade.css">' +
		'<link rel="stylesheet" media="(prefers-color-scheme: dark)" href="' + media + '/css/dark.css">' +
		'<script src="' + resource + '/cbi.js"></script><script src="' + resource + '/luci.js"></script>' +
		'<body theme="normal"><script>L = new LuCI(' + JSON.stringify(env) + ')</script>' +
		'<main id="maincontent"><div id="view"><script>L.require("ui").then(ui => ui.instantiateView(' +
		JSON.stringify(spec.action.path) + '))</script></div></main></body></html>';
}

function result(data) { return { ok: true, data }; }

function scenario(captureAvailable) {
	const calls = [];
	let feed = result({ available: false, connections: [] });
	let status = {
		captureAvailable, running: false, enabled: false, revision: 0, activeRevision: 0, previousRevision: 0,
		nodes: [], imported: false, settings: { device: '', selected: '', default: 'direct', rules: [] }
	};
	let conflict = '';
	let diagnosticsError = '';

	function rpc({ id, method, params }) {
		if (method === 'list') return { jsonrpc: '2.0', id, result: ['sailvia'] };
		const [, object, action, input] = params;
		if (object !== 'sailvia') return { jsonrpc: '2.0', id, result: [0, {}] };
		calls.push({ action, input });
		let response;
		switch (action) {
			case 'status': response = result(status); break;
			case 'diagnostics':
				response = diagnosticsError ? { ok: false, error: diagnosticsError } : result({ ...status, conflict });
				break;
			case 'connections': response = feed; break;
			case 'inspect':
				assert.equal(input.url, 'https://subscription.example.test/feed');
				response = result({ token: 'test-confirmation', count: 1, revision: status.revision });
				break;
			case 'import':
				assert.equal(input.token, 'test-confirmation');
				assert.equal(input.revision, status.revision);
				status = { ...status, revision: 1, imported: true, nodes: [nodeName], refreshed: timestamp };
				response = result(status);
				break;
			case 'refresh': response = { ok: false, error: '测试订阅暂不可用' }; break;
			case 'select':
				assert.equal(input.node, nodeName);
				status = { ...status, revision: 2, preferredNode: nodeName };
				response = result(status);
				break;
			case 'preview': response = result({ current: status, proposed: input.settings, revision: status.revision + 1 }); break;
			case 'apply':
				assert(captureAvailable, 'The preview build must never request apply');
				assert.equal(input.revision, status.revision);
				assert.equal(input.settings.device, '192.0.2.28');
				if (conflict) {
					status = { ...status, lastError: { stage: '接管检查', message: conflict, at: timestamp } };
					response = { ok: false, error: conflict };
					break;
				}
				status = { ...status, revision: status.revision + 1, activeRevision: status.revision + 1,
					settings: input.settings, running: true, enabled: true, lastError: null, started: timestamp };
				response = result(status);
				break;
			default: throw new Error('Unexpected Sailvia method ' + action);
		}
		return { jsonrpc: '2.0', id, result: [0, response] };
	}

	return {
		rpc, calls,
		setFeed(value) { feed = value; },
		setConflict(value) { conflict = value; },
		setDiagnosticsError(value) { diagnosticsError = value; },
		externalChange(device, value) {
			status = { ...status, revision: status.revision + 1,
				settings: { ...status.settings, device, rules: status.settings.rules.map(rule => ({ ...rule, value })) } };
		}
	};
}

async function open(browser, fixture, { viewport, readonly = false } = {}) {
	const page = await browser.newPage({ viewport, colorScheme: 'light' });
	const errors = [];
	page.on('pageerror', error => errors.push(error.message));
	await page.route(origin + '/**', async route => {
		const request = route.request();
		const pathname = new URL(request.url()).pathname;
		if (pathname === routePath) return route.fulfill({ contentType: 'text/html; charset=utf-8', body: frame(readonly) });
		if (request.method() === 'POST') {
			const input = request.postDataJSON();
			const response = Array.isArray(input) ? input.map(fixture.rpc) : fixture.rpc(input);
			return route.fulfill({ json: response });
		}
		const local = pathname.startsWith(resource + '/sailvia/') || pathname === resource + '/view/' + spec.action.path + '.js';
		const root = local ? path.join(packagePath, 'htdocs') : firmware;
		const file = path.join(root, pathname);
		try {
			await fs.access(file);
			return route.fulfill({ path: file });
		} catch (error) {
			if (error.code !== 'ENOENT') throw error;
			return route.fulfill({ status: 404 });
		}
	});
	await page.goto(origin + routePath);
	await page.locator('.sailvia .sv-brand').waitFor();
	return { page, errors };
}

async function heading(page, name) { await page.getByRole('heading', { name, exact: true }).waitFor(); }
async function click(page, name) { await page.getByRole('button', { name, exact: true }).click(); }
async function seen(page, name) { await page.getByText(name, { exact: true }).waitFor(); }

async function go(page, tab, name, narrow = false) {
	if (narrow) await page.getByLabel('Sailvia 页签').selectOption(tab);
	else await page.getByRole('navigation', { name: 'Sailvia' }).getByRole('link', { name, exact: true }).click();
}

async function importAndSelect(page, fixture) {
	await go(page, 'subscriptions', '订阅与节点');
	await heading(page, 'Clash 兼容订阅');
	assert.equal(await page.getByRole('button', { name: '导入订阅', exact: true })
		.evaluate(el => getComputedStyle(el).backgroundColor), 'rgb(41, 99, 239)');
	await click(page, '导入订阅');
	await page.getByLabel('订阅地址').fill('not-https');
	await click(page, '校验订阅');
	await seen(page, '请输入完整的 HTTPS 订阅地址。');
	assert(!fixture.calls.some(call => call.action === 'inspect'));
	await page.getByLabel('订阅地址').fill('https://subscription.example.test/feed');
	await click(page, '校验订阅');
	await heading(page, '校验结果');
	assert(!fixture.calls.some(call => call.action === 'import'));
	await click(page, '确认导入');
	await page.getByRole('radio', { name: nodeName }).check();
	await click(page, '保存选择');
	await page.locator('.sv-feedback').filter({ hasText: '已保存' }).waitFor();
	await click(page, '手动刷新');
	await seen(page, '刷新失败，保留上次成功导入的节点');
	assert(await page.getByRole('radio', { name: /Test egress/ }).isChecked());
}

async function configureRule(page) {
	await go(page, 'rules', '分流规则');
	await click(page, '新增规则');
	await page.getByLabel('匹配值', { exact: true }).fill('example.test');
	await page.getByLabel('规则类型').selectOption('DOMAIN');
	await page.getByLabel('规则出口').selectOption('proxy');
	await page.getByRole('table').getByText('DOMAIN', { exact: true }).waitFor();
	await page.getByRole('table').getByText('默认代理', { exact: true }).waitFor();
	await page.getByRole('button', { name: 'example.test', exact: true }).waitFor();
	await click(page, '返回列表');
}

async function checkCapture(page, fixture) {
	await go(page, 'settings', '设置与诊断');
	await page.getByLabel('测试设备 IPv4').fill('192.0.2.28');
	await seen(page, '已接管 0 台');
	await click(page, '预览并应用');
	await heading(page, '首次启用与配置应用');
	await seen(page.locator('.sv-dialog'), '待接管');
	// Simulate a new conflict between preflight and the atomic apply.
	fixture.setConflict('测试防火墙冲突');
	await click(page, '确认启用');
	await page.locator('.sv-feedback').filter({ hasText: '测试防火墙冲突' }).waitFor();
	await click(page, '关闭');
	await seen(page, '已接管 0 台');
	fixture.setConflict('');
	await page.getByRole('button', { name: '预览并应用', disabled: false }).waitFor();
	await click(page, '预览并应用');
	await click(page, '确认启用');
	await seen(page, '应用成功');
	await click(page, '关闭');
	await seen(page, '已接管 1 台');
	assert.equal(fixture.calls.filter(call => call.action === 'apply').length, 2);
}

async function checkConnections(page, fixture) {
	const started = new Date(Date.now() - 90000).toISOString();
	fixture.setFeed(result({ available: true, connections: [
		{ id: 'domain', targetHost: 'example.test', targetPort: '443', protocol: 'TCP', sourceIp: '192.0.2.28',
			sourcePort: '55000', ruleType: 'DomainSuffix', ruleValue: 'old.example.test', policyGroup: '默认代理',
			exitKind: 'unknown', exit: 'DIRECT', download: 1024, start: started },
		{ id: 'direct', targetIp: '203.0.113.1', targetPort: '80', protocol: 'TCP', sourceIp: '192.0.2.28',
			exitKind: 'direct', download: 0, upload: 0, start: started },
		{ id: 'second', targetHost: 'second-example.test', targetPort: '443', protocol: 'TCP', start: started },
		{ id: 'third', targetHost: 'third-example.test', targetPort: '443', protocol: 'UDP', start: started },
		...Array.from({ length: 4 }, (_, index) => ({
			id: 'excluded-' + index, targetHost: 'unfiltered-' + index + '.test', protocol: 'TCP', start: started
		}))
	] }));
	await go(page, 'overview', '概览');
	await seen(page, '查看全部连接');
	await page.locator('.sv-live .sv-path').waitFor();
	assert.equal(await page.locator('.sv-line:visible').count(), 3);
	assert(await page.locator('.sv-line').first().evaluate(el =>
		el.offsetWidth > el.offsetHeight && getComputedStyle(el, '::after').display !== 'none'));
	await page.getByRole('link', { name: '查看全部连接' }).click();
	await page.getByRole('button', { name: /^example\.test:443/ }).waitFor();
	assert.equal(await page.getByRole('table').getByText('直连', { exact: true }).count(), 1);
	const darkColor = await page.locator('.sv-app').evaluate(el => {
		document.body.setAttribute('theme', 'dark');
		return getComputedStyle(el).backgroundColor;
	});
	assert.equal(darkColor, 'rgb(28, 29, 32)');
	await page.emulateMedia({ colorScheme: 'dark' });
	await page.locator('.sv-app').evaluate(el => el.closest('body').setAttribute('theme', 'normal'));
	assert.equal(await page.getByRole('heading', { name: '实时连接', exact: true })
		.evaluate(el => getComputedStyle(el).backgroundColor), 'rgba(0, 0, 0, 0)');
	await page.setViewportSize({ width: 390, height: 844 });
	assert(await page.locator('.sv-mobile-meta').first().isVisible());
	const search = page.getByRole('searchbox');
	await search.fill('example');
	await seen(page, '3 / 8');
	const firstRow = page.getByRole('button', { name: /^example\.test:443/ });
	await firstRow.click();
	const detail = page.getByRole('complementary', { name: '连接详情' });
	await detail.waitFor();
	assert(!(await search.isVisible()));
	assert.equal(await detail.getByText('DomainSuffix · old.example.test', { exact: true }).count(), 1);
	assert.equal(await detail.getByText('直连', { exact: true }).count(), 0);
	assert.equal(await detail.getByText('#1', { exact: true }).count(), 0);
	assert.equal(await detail.getByText('1.0 KiB', { exact: true }).count(), 1);
	assert((await detail.getByText('未知', { exact: true }).count()) >= 2);
	assert(await page.locator('.sv-app').evaluate(el => el.scrollWidth <= el.clientWidth));
	await seen(detail, '1 / 3');
	assert.equal(await detail.locator('.sv-path li').count(), 4);
	assert.equal(await detail.locator('.sv-line:visible').count(), 3);
	assert(await detail.locator('.sv-line:visible').first().evaluate(el =>
		el.offsetHeight > el.offsetWidth && getComputedStyle(el, '::after').display !== 'none'));
	assert(await detail.getByRole('button', { name: '上一条' }).isDisabled());
	await click(detail, '下一条');
	await seen(detail, 'second-example.test:443');
	await seen(detail, '2 / 3');
	await click(detail, '下一条');
	await seen(detail, 'third-example.test:443');
	await seen(detail, '3 / 3');
	assert(await detail.getByRole('button', { name: '下一条' }).isDisabled());
	await click(detail, '上一条');
	await seen(detail, 'second-example.test:443');
	await click(detail, '返回列表');
	assert.equal(await search.inputValue(), 'example');
	await seen(page, '3 / 8');
	const previous = page.getByRole('button', { name: /^second-example\.test:443/ });
	assert(await previous.evaluate(el => el === document.activeElement));
	await search.fill('none');
	await seen(page, '没有符合筛选条件的连接');
	await click(page, '暂停刷新');
	await seen(page, '连接数据已过期');
	assert.equal(await page.getByRole('button', { name: /^example\.test:443/ }).count(), 0);
	await page.locator('.sv-connection-foot').getByText(/上次更新于/).waitFor();
	fixture.setFeed(result({ available: true, connections: [] }));
	await click(page, '恢复刷新');
	await seen(page, '暂无活动连接');
	fixture.setFeed({ ok: false, error: 'Mihomo 请求失败' });
	await seen(page, '核心暂不可用');
	assert.equal(await page.getByText('暂无活动连接', { exact: true }).count(), 0);
}

async function checkPolling(page, fixture) {
	await page.setViewportSize({ width: 1280, height: 900 });
	await go(page, 'settings', '设置与诊断');
	fixture.setDiagnosticsError('无法读取状态');
	await seen(page, '暂时无法读取诊断');
	assert.equal(await page.locator('.sv-health').innerText(), '状态未知');
	assert.equal(await page.getByText('已接管 1 台', { exact: true }).count(), 0);
	fixture.setDiagnosticsError('');
	fixture.externalChange('192.0.2.31', 'new.example.test');
	await page.waitForFunction(() => document.querySelector('[aria-label="测试设备 IPv4"]')?.value === '192.0.2.31');
	assert.equal(await page.getByLabel('测试设备 IPv4').inputValue(), '192.0.2.31');

	await go(page, 'rules', '分流规则');
	await click(page, 'new.example.test');
	await page.getByLabel('匹配值', { exact: true }).fill('draft.example.test');
	fixture.externalChange('192.0.2.31', 'external.example.test');
	await page.locator('.sv-feedback').filter({ hasText: /配置已在其他页面更新/ }).waitFor();
	const previews = fixture.calls.filter(c => c.action === 'preview').length;
	await click(page, '校验配置');
	await page.locator('.sv-feedback').filter({ hasText: /旧草稿/ }).waitFor();
	assert.equal(fixture.calls.filter(c => c.action === 'preview').length, previews);
	assert.equal(await page.getByLabel('匹配值', { exact: true }).inputValue(), 'draft.example.test');
	await click(page, '放弃更改');
	await page.getByRole('button', { name: 'external.example.test', exact: true }).waitFor();
}

async function main() {
	const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined });
	try {
		const full = scenario(true);
		const { page, errors } = await open(browser, full, { viewport: { width: 1200, height: 900 } });
		await heading(page, '先用一台设备验证分流');
		await seen(page, '暂无接管流量');
		await importAndSelect(page, full);
		await configureRule(page);
		await checkCapture(page, full);
		await checkConnections(page, full);
		await checkPolling(page, full);
		assert.deepEqual(errors, []);
		await page.close();

		const preview = scenario(false);
		const locked = await open(browser, preview, { viewport: { width: 390, height: 844 } });
		await heading(locked.page, '先查看首版工作流程');
		await go(locked.page, 'settings', '设置与诊断', true);
		await locked.page.getByLabel('测试设备 IPv4').fill('192.0.2.28');
		await click(locked.page, '预览配置');
		await heading(locked.page, '配置预览');
		assert.equal(await locked.page.getByRole('button', { name: '确认启用' }).count(), 0);
		await click(locked.page, '关闭预览');
		assert(!preview.calls.some(call => ['apply', 'disable', 'rollback'].includes(call.action)));
		assert.deepEqual(locked.errors, []);
		await locked.page.close();

		const reader = await open(browser, scenario(true), { readonly: true });
		await go(reader.page, 'subscriptions', '订阅与节点');
		assert(await reader.page.getByRole('button', { name: '导入订阅', exact: true }).isDisabled());
		assert.deepEqual(reader.errors, []);
		console.log('Sailvia LuCI smoke passed (native loader, JSON-RPC, all five views, mobile, theme, preview lock and read-only).');
	} finally {
		await browser.close();
	}
}

main().catch(error => {
	console.error(error);
	process.exitCode = 1;
});
