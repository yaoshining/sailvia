'use strict';
'require baseclass';
'require sailvia.widgets as w';

const { box, el, btn, badge, title, icon, select, field, notice } = w;
const kinds = [
	['SRC-IP-CIDR', '来源 IPv4 / CIDR'], ['DOMAIN', '完整域名'], ['DOMAIN-SUFFIX', '域名后缀'],
	['IP-CIDR', '目标网段（IPv4）'], ['GEOSITE', '站点分类（GeoSite）'], ['GEOIP', '地理位置（GeoIP）']
];
const targets = [['direct', '直连'], ['proxy', '默认代理']];
const label = target => target === 'proxy' ? '默认代理' : '直连';
const number = i => String(i + 1).padStart(2, '0');

function changeRows(current, draft) {
	const rows = [];
	function add(name, before, after) {
		if (before !== after) rows.push(box('sv-change', el('strong', { class: 'sv-blue' }, name),
			el('span', {}, before || '—'), icon('arrow-right', 14), el('strong', {}, after || '—')));
	}
	add('设备', current.device, draft.device);
	add('出口', current.selected, draft.selected);
	add('默认策略', label(current.default), label(draft.default));
	const old = current.rules || [];
	const description = r => r && (r.enabled ? '' : '已停用 · ') + r.kind + ' ' + r.value + ' → ' + label(r.exit);
	for (let i = 0; i < Math.max(old.length, draft.rules.length); i++) {
		const a = old[i], b = draft.rules[i];
		const onlyValue = a && b && a.exit === b.exit && a.enabled === b.enabled && a.kind === b.kind;
		add('#' + number(i), onlyValue ? a.value : description(a), onlyValue ? b.value : description(b));
	}
	return rows;
}

function render(app) {
	const items = app.draft.rules;
	const readonly = !app.canWrite;
	const list = box('sv-table');
	const right = box('sv-stack');
	const summary = box('sv-card');
	const fallback = box('sv-between sv-fallback');
	const search = w.search('搜索匹配值或策略', value => { app.ruleQuery = value; drawTable(); }, app.ruleQuery);
	let dragIndex;
	const add = btn('新增规则', () => {
		if (items.length >= 128) return;
		app.ruleQuery = '';
		items.push({ kind: 'DOMAIN-SUFFIX', value: '', exit: 'direct', enabled: true });
		app.dirty = true;
		edit(items.length - 1, true);
	}, 'sv-primary', 'plus');
	add.disabled = readonly || items.length >= 128;

	function edit(index, isNew = false) {
		app.ruleIndex = index;
		app.ruleBackup = isNew || index == null ? null : { ...items[index] };
		render(app);
		if (index != null) rightFocus(app);
	}

	function rightFocus(app) {
		const input = app.content.querySelector('.sv-editor input');
		if (input) input.focus({ preventScroll: true });
	}

	function changed() {
		app.dirty = true;
		app.ruleError = null;
		drawTable();
		drawPreview();
	}

	function move(from, to) {
		if (readonly || !Number.isInteger(from) || !items[from] || !items[to] || from === to || app.ruleQuery) return;
		const editing = items[app.ruleIndex];
		items.splice(to, 0, items.splice(from, 1)[0]);
		if (editing) app.ruleIndex = items.indexOf(editing);
		app.dirty = true;
		app.ruleError = null;
		render(app);
	}

	function drawTable() {
		const query = (app.ruleQuery || '').trim().toLowerCase();
		const rows = items.map((rule, i) => {
			if (![rule.kind, rule.value, label(rule.exit)].join(' ').toLowerCase().includes(query)) return null;
			const current = app.ruleIndex === i;
			const handle = btn('', null, 'sv-plain sv-grab', 'grip-vertical', '拖动或用上下键移动规则 ' + number(i));
			handle.draggable = true;
			handle.disabled = readonly || !!app.ruleQuery;
			handle.ondragstart = ev => {
				dragIndex = i;
				ev.dataTransfer.setData('text/plain', String(i));
				ev.dataTransfer.effectAllowed = 'move';
			};
			handle.ondragend = () => { dragIndex = null; };
			handle.onkeydown = ev => {
				if (!['ArrowUp', 'ArrowDown'].includes(ev.key)) return;
				ev.preventDefault();
				const to = i + (ev.key === 'ArrowUp' ? -1 : 1);
				if (items[to]) {
					move(i, to);
					app.content.querySelectorAll('.sv-grab')[to].focus();
				}
			};
			const toggle = btn('', () => { rule.enabled = !rule.enabled; changed(); }, 'sv-toggle', null, '启用规则 ' + number(i));
			toggle.setAttribute('role', 'switch');
			toggle.setAttribute('aria-checked', String(rule.enabled));
			toggle.disabled = readonly;
			const row = el('tr', { class: current ? 'sv-selected' : rule.enabled ? '' : 'sv-inactive' },
				el('td', {}, handle), el('td', {}, number(i)),
				el('td', {}, badge(rule.kind, current ? 'info' : 'neutral')),
				el('td', {}, btn(rule.value || '待填写', () => edit(i), 'sv-rule-value'),
					app.ruleError && app.ruleError.index === i && icon('circle-alert', 15, 'sv-red')),
				el('td', {}, box('sv-flex', rule.exit === 'proxy' ? icon('layers', 16, 'sv-blue') : icon('arrow-right', 16, 'sv-green'), label(rule.exit))),
				el('td', {}, toggle),
				el('td', {}, btn('', () => edit(i), 'sv-plain', 'ellipsis', '编辑规则 ' + number(i))));
			row.ondragover = ev => { if (dragIndex != null) ev.preventDefault(); };
			row.ondrop = ev => { ev.preventDefault(); move(dragIndex, i); };
			return row;
		}).filter(Boolean);
		list.replaceChildren(rows.length ? el('table', { class: 'sv-rule-table' },
			el('thead', {}, el('tr', {}, ['', '优先级', '规则类型', '匹配值', '出站策略', '启用', ''].map(name => el('th', {}, name)))),
			el('tbody', {}, rows)) : w.empty(query ? 'search-x' : 'list-ordered', query ? '没有匹配的规则' : '尚未添加分流规则',
				query ? '换一个匹配值或策略试试。' : '添加规则前，所有接管的连接都将使用默认策略。'));
	}

	function drawPreview() {
		const diff = changeRows(app.status.settings, app.draft);
		const locked = app.status.captureAvailable === false;
		const apply = btn(locked ? '预览配置' : '应用变更', () => app.preview(), 'sv-primary');
		apply.disabled = readonly || !!app.ruleError || app.status.revision !== app.draftRevision;
		summary.replaceChildren(box('sv-pad sv-stack', title('应用前预览', diff.length + ' 项变更'),
			diff.length ? box('sv-stack sv-changes', diff) : el('p', {}, '暂无配置变更。'),
			app.ruleError && notice('error', '校验未通过，请先修正规则 #' + number(app.ruleError.index) + '。')),
			box('sv-between sv-footer', el('small', {}, locked ? '接管已锁定' :
				app.status.activeRevision ? '确认前保持 v' + app.status.activeRevision : '确认前不接管设备'), apply));
	}

	function editor(i) {
		const rule = items[i];
		const invalid = app.ruleError && app.ruleError.index === i;
		const error = el('p', { class: 'sv-red', role: 'alert' }, invalid && app.ruleError.message);
		function update(key, value) {
			rule[key] = value;
			error.textContent = '';
			match.removeAttribute('aria-invalid');
			changed();
		}
		const kind = select(kinds, rule.kind, ev => update('kind', ev.target.value), '规则类型');
		const target = select(targets, rule.exit, ev => update('exit', ev.target.value), '规则出口');
		const match = el('input', { type: 'text', value: rule.value, placeholder: '填写匹配值', 'aria-label': '匹配值',
			'aria-invalid': invalid ? 'true' : null, input: ev => update('value', ev.target.value) });
		function remove() {
			items.splice(i, 1);
			app.dirty = true;
			app.ruleError = null;
			edit(null);
		}
		const cancel = btn('取消', () => {
			if (!app.ruleBackup) return remove();
			items[i] = app.ruleBackup;
			app.ruleError = null;
			edit(null);
		});
		const retry = btn(invalid ? '重新校验' : '校验配置', () => app.preview(), 'sv-blue', 'refresh-cw');
		const up = btn('', () => move(i, i - 1), 'sv-plain', 'arrow-up', '上移');
		const down = btn('', () => move(i, i + 1), 'sv-plain', 'arrow-down', '下移');
		up.disabled = !i || !!app.ruleQuery;
		down.disabled = i === items.length - 1 || !!app.ruleQuery;
		const del = btn('删除规则', remove, 'sv-red sv-plain', 'trash-2');
		if (readonly) [match, kind, target, del, up, down, cancel, retry].forEach(node => node.disabled = true);
		return box('sv-card sv-editor', box('sv-between sv-editor-head', title('编辑规则', '#' + number(i)),
			btn('', () => edit(null), 'sv-plain', 'x', '返回列表')),
			box('sv-pad sv-stack', field('规则类型', kind), box('sv-form', field('匹配值', match), error),
				field('出站策略', target), box('sv-between', el('small', {}, app.ruleQuery ? '清除搜索后可调整顺序' : '调整优先级'), box('sv-flex', up, down))),
			box('sv-between sv-footer', del, box('sv-actions', cancel, retry)));
	}

	const discard = btn('放弃更改', () => {
		app.resetDraft();
		app.note('');
		render(app);
	}, 'sv-plain sv-blue', 'undo-2');
	discard.disabled = readonly;
	fallback.append(box('sv-grow', el('strong', {}, '默认策略'), el('p', {}, '没有规则命中时使用')));
	for (const [value, text] of targets) {
		const radio = el('input', { type: 'radio', name: 'sv-default', value, change: () => {
			app.draft.default = value;
			changed();
		} });
		radio.disabled = readonly;
		radio.checked = app.draft.default === value;
		fallback.append(el('label', { class: 'sv-flex' }, radio, text));
	}
	const current = app.status.activeRevision;
	const left = box('sv-card', box('sv-between sv-pad sv-rule-head',
		box('', title('分流规则', items.length), el('p', {}, '从上到下匹配，命中第一条后停止。')),
		box('sv-flex', search, add)), list, fallback,
		box('sv-between sv-footer', box('sv-flex', icon('file-check-2', 17, 'sv-green'),
			current ? '当前配置 v' + current + ' · 已启用 ' + (app.status.settings.rules || []).filter(r => r.enabled).length + ' 条' : '尚未应用配置'), discard));
	if (app.ruleIndex != null && items[app.ruleIndex]) right.append(editor(app.ruleIndex));
	right.append(summary);
	drawTable();
	drawPreview();
	app.content.replaceChildren(box('sv-rule-layout', left, right));
}

function showError(app, message) {
	const hit = /第\s*(\d+)\s*条规则/.exec(message);
	if (!hit) return false;
	const index = Number(hit[1]) - 1;
	if (!app.draft.rules[index]) return false;
	if (app.ruleIndex !== index) app.ruleBackup = { ...app.draft.rules[index] };
	app.ruleQuery = '';
	app.ruleError = { index, message };
	app.ruleIndex = index;
	render(app);
	app.content.querySelector('[aria-invalid=true]').focus();
	return true;
}

return baseclass.extend({ render, showError, changeRows });
