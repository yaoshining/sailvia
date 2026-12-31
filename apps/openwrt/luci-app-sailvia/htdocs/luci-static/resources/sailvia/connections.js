'use strict';
'require baseclass';
'require sailvia.widgets as w';

const { el, box, icon, btn, select, badge, size, exitName } = w;

function options(picker, values, empty, selected) {
	const names = ['', ...Array.from(new Set(values.concat(selected).filter(Boolean))).sort()];
	if (picker.options.length !== names.length || names.some((value, i) => value !== picker.options[i].value))
		picker.replaceChildren(...names.map(value => el('option', { value }, value || empty)));
	picker.value = selected;
}

function focus(root, key) {
	const found = Array.from(root.querySelectorAll('[data-focus-key]')).find(node =>
		node.dataset.focusKey === key && node.getClientRects().length && !node.disabled);
	if (found) found.focus({ preventScroll: true });
	return !!found;
}

function table(app, rows, show) {
	return el('table', { class: 'sv-live-table' },
		el('thead', {}, el('tr', {}, ['目标地址', '命中规则', '策略组', '实际出口', '连接流量'].map(label => el('th', { scope: 'col' }, label)))),
		el('tbody', {}, rows.map(row => {
			const selected = app.selected === row.id;
			const open = el('button', { type: 'button', class: 'sv-row-open', 'data-focus-key': 'row:' + row.id,
				'aria-expanded': String(selected), 'aria-label': (row.targetHost || row.targetIp || '未知') +
					(row.targetPort ? ':' + row.targetPort : ''), click: () => show(row) },
				w.target(row, true), icon('chevron-right', 16, 'sv-mobile'),
				box('sv-mobile sv-mobile-meta', box('sv-flex', icon('laptop', 14), row.routerLocal ? '路由器本机' : app.hosts[row.sourceIp] || row.sourceIp || '未知',
					icon('arrow-right', 14), icon('navigation', 14, 'sv-orange'), exitName(row)), w.traffic(row)));
			const hasValue = row.ruleType && row.ruleType.toLowerCase() !== 'match' && row.ruleValue;
			return el('tr', { class: selected ? 'sv-selected' : '', click: e => { if (!open.contains(e.target)) show(row); } },
				el('td', {}, open),
				el('td', {}, hasValue ? row.ruleType : w.ruleName(row), hasValue && el('small', {}, row.ruleValue)),
				el('td', {}, w.groupName(row)),
				el('td', { class: row.exitKind === 'direct' ? 'sv-green' : row.exitKind === 'proxy' ? '' : 'sv-muted' }, exitName(row)),
				el('td', {}, box('sv-bytes', box('', icon('arrow-down', 14), size(row.download)), box('', icon('arrow-up', 14), size(row.upload))),
					selected && icon('chevron-right', 16, 'sv-blue sv-current-arrow')));
		})));
}

function drawer(app, rows, index, show) {
	const row = rows[index];
	const back = btn('', () => show(null), 'sv-plain', 'x', '返回列表');
	back.prepend(icon('arrow-left', 19, 'sv-mobile'));
	const prev = btn('', () => show(rows[index - 1]), 'sv-plain', 'chevron-up', '上一条');
	const next = btn('', () => show(rows[index + 1]), 'sv-plain', 'chevron-down', '下一条');
	prev.disabled = index === 0;
	next.disabled = index === rows.length - 1;
	[back, prev, next].forEach((button, i) => button.dataset.focusKey = 'detail:' + i);
	app.detailsTitle = el('h4', { tabindex: '-1', 'data-focus-key': 'detail' }, '连接详情');
	return el('aside', { class: 'sv-detail', 'aria-label': '连接详情' },
		box('sv-detail-head', app.detailsTitle, box('sv-flex sv-end', prev, (index + 1) + ' / ' + rows.length, next), back),
		box('sv-detail-body',
			box('sv-target', el('small', {}, '目标地址'), w.target(row)),
			w.path(row, app.hosts), w.traffic(row, true),
			box('sv-detail-foot', icon('waypoints', 16), '路径来自 Mihomo 运行数据')));
}

function update(app) {
	const root = app.connectionCard;
	const plan = app.status.privatePlan;
	app.privateConnectionNote.replaceChildren();
	if (plan && app.status.enabled) app.privateConnectionNote.append(w.notice('info', 'Tailscale 私网 · ' + plan.peers.length + ' 个设备地址',
		'这条路径由系统内核转发，不出现在 Mihomo 连接列表。'));
	const active = document.activeElement;
	const focusKey = root.contains(active) && active.dataset.focusKey;
	const all = app.feed.rows, filters = app.filters;
	options(app.sourcePicker, all.map(row => row.sourceIp), '全部设备', filters.source);
	options(app.exitPicker, all.map(exitName), '全部出口', filters.exit);
	const query = filters.target.trim().toLowerCase();
	const rows = all.filter(row => (!filters.source || filters.source === row.sourceIp) &&
		(!filters.exit || filters.exit === exitName(row)) &&
		[row.targetHost, row.targetIp].filter(Boolean).join(' ').toLowerCase().includes(query));
	const filtered = [filters.source, filters.exit, query].filter(Boolean).length;
	app.filterCount.textContent = filtered ? '已筛选 ' + filtered + ' 项' : '';
	app.connectionCount.hidden = app.feed.state !== 'fresh';
	app.connectionCount.textContent = filtered ? rows.length + ' / ' + all.length : String(all.length);
	const index = rows.findIndex(row => row.id === app.selected);
	function show(row) {
		const old = app.selected;
		app.selected = row ? row.id : '';
		update(app);
		if (row) app.detailsTitle.focus();
		else if (!focus(root, 'row:' + old)) app.targetFilter.focus();
	}
	app.connectionList.replaceChildren(rows.length ? table(app, rows, show) : app.feedEmpty(all.length > 0));
	app.connectionFoot.replaceChildren(box('sv-flex', icon('shield-check', 15), '仅显示经过 Sailvia 的连接，不保存记录'),
		el('span', {}, (app.paused ? '已暂停 · ' : '') + app.feedTime()));
	root.classList.toggle('sv-detail-open', index >= 0);
	const oldDrawer = root.querySelector('.sv-detail');
	if (oldDrawer) oldDrawer.remove();
	if (index >= 0) root.append(drawer(app, rows, index, show));
	else app.selected = '';
	if (focusKey && !focus(root, focusKey)) app.targetFilter.focus();
}

function render(app) {
	const filters = app.filters;
	app.sourcePicker = select([], '', ev => { filters.source = ev.target.value; update(app); }, '来源设备');
	app.exitPicker = select([], '', ev => { filters.exit = ev.target.value; update(app); }, '筛选出口');
	const input = w.search('搜索目标域名或 IP', value => { filters.target = value; update(app); }, filters.target);
	app.targetFilter = input.querySelector('input');
	const pause = btn('', () => {
		app.paused = !app.paused;
		render(app);
		app.connectionCard.querySelector('[aria-pressed]').focus();
		if (!app.paused) app.update();
	});
	pause.append(icon(app.paused ? 'play' : 'pause', 16), app.paused ? '恢复刷新' : '暂停刷新');
	pause.setAttribute('aria-pressed', String(!!app.paused));
	app.connectionCount = badge('');
	app.filterCount = el('small', {});
	app.connectionList = box('sv-table');
	app.connectionFoot = box('sv-connection-foot');
	app.connectionCard = box('sv-card sv-connection-card',
		box('sv-list-panel',
			box('sv-list-controls',
				box('sv-between', el('h3', { 'aria-label': '实时连接' }, '实时连接', app.connectionCount), pause),
				box('sv-filters', box('sv-picker', icon('laptop', 16), app.sourcePicker), input,
					box('sv-picker', icon('navigation', 16), app.exitPicker),
					box('sv-between', app.filterCount, btn('清除筛选', () => app.clearFilters(), 'sv-plain sv-blue')))),
			app.connectionList, app.connectionFoot));
	app.privateConnectionNote = box('');
	app.content.replaceChildren(app.privateConnectionNote, app.connectionCard);
	update(app);
}

return baseclass.extend({ render, update });
