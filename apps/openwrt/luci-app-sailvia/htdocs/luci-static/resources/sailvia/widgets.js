'use strict';
'require baseclass';
'require ui';

// LuCI treats a bare string child as HTML. Always pass an array, including for
// host names, subscription node names and messages from the daemon.
function el(tag, attrs, ...children) {
	return E(tag, attrs, children.flat().filter(child => child != null && child !== false));
}

function box(cls, ...children) {
	return el('div', { class: cls }, ...children);
}

function icon(name, size = 18, cls = '') {
	const ns = 'http://www.w3.org/2000/svg';
	const svg = document.createElementNS(ns, 'svg');
	svg.setAttribute('class', 'sv-icon ' + cls);
	svg.setAttribute('width', size);
	svg.setAttribute('height', size);
	svg.setAttribute('stroke-width', '1.85');
	svg.setAttribute('aria-hidden', 'true');
	const use = document.createElementNS(ns, 'use');
	use.setAttribute('href', L.resource('sailvia/icons.svg') + '?v=3#' + name);
	svg.append(use);
	return svg;
}

function badge(value, tone = 'info') {
	return el('span', { class: 'sv-tag sv-' + tone }, value);
}

function stamp(name, tone) {
	return el('span', { class: 'sv-stamp sv-' + tone }, icon(name, 22));
}

function title(text, count) {
	return el('h3', { 'aria-label': text }, text, count != null && badge(count));
}

function btn(text, callback, tone = '', glyph, label) {
	return el('button', { type: 'button', class: ('sv-button ' + tone).trim(), click: callback,
		'aria-label': label || null, title: !text && label || null }, glyph && icon(glyph, 16), text);
}

function link(tab, text, glyph = 'arrow-right') {
	return el('a', { class: 'sv-link', href: '#' + tab }, text, icon(glyph, 16));
}

function select(options, value, change, label) {
	const node = el('select', { 'aria-label': label, change },
		options.map(([key, name]) => el('option', { value: key }, name)));
	node.value = value;
	return node;
}

function field(label, input) {
	return el('label', { class: 'sv-field' }, el('span', {}, label), input);
}

function search(placeholder, onInput, value = '') {
	return el('label', { class: 'sv-search' }, icon('search', 16), el('input', {
		type: 'search', value, 'aria-label': placeholder, placeholder, input: e => onInput(e.target.value)
	}));
}

function notice(tone, message, detail) {
	return box('sv-notice sv-' + tone, icon(({ ok: 'circle-check', error: 'circle-alert', warn: 'triangle-alert' })[tone] || 'info'),
		box('', el('strong', {}, message), detail && el('p', {}, detail)));
}

function empty(glyph, text, detail, action) {
	return el('div', { class: 'sv-empty', role: 'status' }, stamp(glyph, glyph === 'cloud-off' || glyph === 'clock' ? 'warn' : glyph === 'circle-check' ? 'ok' : 'info'),
		box('sv-grow', el('strong', {}, text), detail && el('p', {}, detail)), action);
}

function theme(node) {
	const explicit = document.body.matches('[theme=dark], [theme=light]') ||
		document.documentElement.matches('[data-theme=dark], [data-theme=light], [data-darkmode]');
	node.classList.toggle('sv-auto-dark', !explicit && window.matchMedia('(prefers-color-scheme: dark)').matches);
}

function modal(name, content) {
	theme(ui.showModal(name, [box('sv-modal', ...content)], 'sailvia', 'sv-dialog'));
}

function clock(value, date = false) {
	const d = new Date(value);
	if (!value || !Number.isFinite(d.getTime())) return '未知';
	const time = d.toTimeString().slice(0, 8);
	if (!date) return time;
	return (d.toDateString() === new Date().toDateString() ? '今天' : d.toLocaleDateString()) + ' ' + time;
}

function elapsed(value, short = false) {
	const start = Date.parse(value);
	if (!Number.isFinite(start)) return '未知';
	const seconds = Math.max(0, Math.floor((Date.now() - start) / 1000));
	const values = [Math.floor(seconds / 3600), Math.floor(seconds / 60) % 60, seconds % 60];
	if (short && !values[0]) values.shift();
	return values.map(part => String(part).padStart(2, '0')).join(':');
}

function size(value) {
	if (!Number.isFinite(value) || value < 0) return '未知';
	let unit = 0;
	while (value >= 1024 && unit < 3) { value /= 1024; unit++; }
	return (unit ? value.toFixed(1) : value) + ' ' + ['B', 'KiB', 'MiB', 'GiB'][unit];
}

function exitName(row) {
	if (row.exitKind === 'direct') return '直连';
	return row.exitKind === 'proxy' && row.exit ? row.exit : '未知';
}

function groupName(row) {
	if (row.policyGroup === 'Sailvia Proxy') return '默认代理';
	return row.policyGroup || (row.exitKind === 'direct' || row.fixedExit ? '不适用' : '未知');
}

function ruleName(row) {
	if (!row.ruleType) return '未知';
	if (row.ruleType.toLowerCase() === 'match') return '默认策略';
	return row.ruleType + (row.ruleValue ? ' · ' + row.ruleValue : '');
}

// A path is an observation, not a replay against today's rule order or selection.
function path(row, hosts) {
	const ip = row.sourceIp || '未知';
	const endpoint = ip + (row.sourceIp && row.sourcePort && row.sourcePort !== '0' ? ':' + row.sourcePort : '');
	const hops = [
		['laptop', '来源设备', row.routerLocal ? '路由器本机' : hosts[ip] || endpoint, (row.routerLocal || hosts[ip]) && endpoint],
		['split', '命中规则', ruleName(row)],
		['layers', '策略组', groupName(row)],
		['navigation', '实际出口', exitName(row)]
	];
	return el('ol', { class: 'sv-path sv-dots', 'aria-label': '连接路径' }, hops.map(([glyph, label, value, detail]) =>
		el('li', {}, el('span', { class: 'sv-station' }, icon(glyph, 23)),
			box('sv-hop', el('span', {}, label), el('strong', {}, value, detail && el('small', {}, detail))),
			el('span', { class: 'sv-line', 'aria-hidden': 'true' }, el('i', {})))));
}

// Keep lookups local: a connection must never cause a remote favicon request.
const sites = {
	'github.com': 'github', 'githubusercontent.com': 'github', 'openai.com': 'openai',
	'youtube.com': 'youtube', 'spotify.com': 'spotify', 'bilibili.com': 'bilibili',
	'docker.io': 'docker', 'docker.com': 'docker', 'cloudflare.com': 'cloudflare', 'apple.com': 'apple'
};

function siteIcon(host, pixels) {
	const name = (host || '').toLowerCase().replace(/\.$/, '');
	const key = Object.keys(sites).find(domain => name === domain || name.endsWith('.' + domain));
	return key ? icon('site-' + sites[key], pixels, 'sv-site-' + sites[key]) : icon('globe', pixels, 'sv-muted');
}

function target(row, compact = false) {
	const host = row.targetHost || row.targetIp;
	const port = host && row.targetPort && row.targetPort !== '0' ? row.targetPort : '';
	const name = host && host.includes(':') && port ? '[' + host + ']' : host || '未知';
	const kind = (row.protocol || '未知') + (row.applicationProtocol ? ' · ' + row.applicationProtocol : '');
	return box('sv-dest', siteIcon(row.targetHost, compact ? 21 : 26),
		box('sv-grow', el('strong', {}, name, port && el('span', { class: compact ? 'sv-mobile' : '' }, ':' + port)),
			compact && el('small', { class: 'sv-desktop' }, kind, port && ' · ' + port)),
		!compact && badge(kind, 'neutral'));
}

function traffic(row, detail = false) {
	return box(detail ? 'sv-totals' : 'sv-traffic', [
		['arrow-down', '下载', size(row.download)], ['arrow-up', '上传', size(row.upload)],
		['clock-3', '时长', elapsed(row.start, true)]
	].map(([glyph, name, value]) => box('', el('span', {}, icon(glyph, 15), detail && name), el('strong', {}, value))));
}

return baseclass.extend({
	el, box, icon, badge, stamp, title, btn, link, select, field, search, notice, empty, theme, modal,
	clock, elapsed, size, exitName, groupName, ruleName, path, target, traffic
});
