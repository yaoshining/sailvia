'use strict';
'require baseclass';
'require ui';
'require sailvia.widgets as w';

const { box, el, btn, badge, icon, stamp, title, notice, field, select } = w;
const weeks = ['每周日', '每周一', '每周二', '每周三', '每周四', '每周五', '每周六', '每天', '按间隔'];
const hourLabel = hour => String(hour).padStart(2, '0') + ':00';

function scheduleLabel(schedule = {}) {
	if (!schedule.auto) return schedule.boot ? '开机刷新' : '仅手动刷新';
	const plan = schedule.week === 8 ? '每 ' + schedule.interval + ' 小时' : weeks[schedule.week] + ' ' + hourLabel(schedule.hour);
	return schedule.boot ? plan + ' · 开机刷新' : plan;
}

function scheduleEditor(schedule = {}) {
	const auto = el('input', { type: 'checkbox', change: update });
	const boot = el('input', { type: 'checkbox' });
	auto.checked = !!schedule.auto;
	boot.checked = !!schedule.boot;
	const week = select(weeks.map((label, i) => [String(i), label]), schedule.week ?? 7, update, '刷新频率');
	const hour = select(Array.from({ length: 24 }, (_, i) => [String(i), hourLabel(i)]), schedule.hour ?? 3, null, '刷新时间');
	const interval = select(Array.from({ length: 24 }, (_, i) => [String(i + 1), (i + 1) + ' 小时']), schedule.interval || 24, null, '刷新间隔');
	const time = box('', field('刷新时间', hour));
	const every = box('', field('刷新间隔', interval));
	const timing = box('', box('sv-feed-timing', field('刷新频率', week), time, every),
		el('small', {}, '服务运行时按路由器本地时间执行。'));

	function update() {
		timing.hidden = !auto.checked;
		time.hidden = week.value === '8';
		every.hidden = !time.hidden;
	}
	update();
	return {
		controls: box('sv-form', box('sv-actions sv-feed-options',
			el('label', { class: 'sv-flex' }, auto, '自动刷新'), el('label', { class: 'sv-flex' }, boot, '开机刷新')), timing),
		read: () => ({ auto: auto.checked, boot: boot.checked, week: Number(week.value),
			hour: Number(hour.value), interval: Number(interval.value) })
	};
}

function confirmImport(app, revision, feed, draft, info) {
	const send = btn('确认导入', () => {
		ui.hideModal();
		app.perform('import', [revision, info.token], feed ? '订阅地址和节点已更新。' : '订阅已导入。请选择出口节点。', true);
	}, 'sv-primary', 'download');
	w.modal('校验结果', [
		box('sv-flex', stamp('check', 'ok'), box('', el('strong', {}, '校验通过'),
			el('p', {}, feed ? '确认后将替换「' + feed.name + '」的订阅地址和节点。' : '确认后将添加一条独立订阅。'))),
		box('sv-summary', [['订阅备注', draft.name || (feed ? feed.name : '自动命名')],
			['刷新计划', scheduleLabel(draft.schedule) + ((draft.schedule.auto || draft.schedule.boot) && app.status.captureAvailable === false ? '（已暂停）' : '')],
			['解析节点', info.count + ' 个可导入']].map(([label, value]) =>
			box('sv-between', el('span', {}, label), el('strong', {}, value)))),
		box('sv-actions sv-footer', btn('返回修改', () => feedDialog(app, revision, feed, draft)), send)
	]);
}

function feedDialog(app, revision, feed, draft = feed || {}) {
	const name = el('input', { type: 'text', 'aria-label': '订阅备注', value: draft.name || '', autocomplete: 'off',
		placeholder: feed ? '留空保留原备注' : '留空自动命名' });
	const address = el('input', { type: 'url', 'aria-label': '订阅地址', placeholder: feed ? '留空保留原地址' : 'https://',
		autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false', maxlength: 4096 });
	const schedule = scheduleEditor(draft.schedule);
	const error = el('div', { role: 'alert', class: 'sv-red' });
	const form = box('sv-form', field('订阅备注', name), field('订阅地址', address), error,
		el('small', { class: 'sv-flex' }, icon('lock-keyhole', 15), feed ?
			'填写新链接并校验后才能替换。留空只保存备注和计划。' : '请使用公开 HTTPS 链接，保存后地址将隐藏。'),
		schedule.controls);
	const action = () => feed && !address.value.trim() ? '保存修改' : '校验订阅';
	const save = btn(action(), async () => {
		const raw = address.value.trim();
		const next = { name: name.value.trim(), schedule: schedule.read() };
		if (feed && !raw) {
			ui.hideModal();
			return app.perform('editFeed', [revision, feed.id, next.name, next.schedule], '订阅备注和刷新计划已保存。', true);
		}
		try {
			const url = new URL(raw);
			if (!/^https:\/\//i.test(raw) || url.protocol !== 'https:' || !url.hostname || url.username || url.password ||
				url.port === '0' || /[\s#]/.test(raw)) throw new Error();
		} catch (_) {
			address.setAttribute('aria-invalid', 'true');
			error.textContent = '请输入完整的 HTTPS 订阅地址。';
			address.focus();
			return;
		}
		const inputs = form.querySelectorAll('input:enabled, select:enabled');
		inputs.forEach(input => input.disabled = true);
		save.disabled = true;
		save.textContent = '正在校验…';
		error.textContent = '';
		try {
			const info = await app.request('inspect', [revision, raw, feed ? feed.id : '', next.name, next.schedule]);
			if (!address.isConnected || !address.getClientRects().length) return;
			if (!info.count) throw new Error('订阅中没有可用的节点，请检查订阅内容或更换地址。');
			address.value = '';
			confirmImport(app, revision, feed, next, info);
		} catch (err) {
			error.replaceChildren(notice('error', '校验失败 · 未保存', err.message));
			save.textContent = '重新校验';
			save.disabled = false;
			inputs.forEach(input => input.disabled = false);
		}
	}, 'sv-primary');
	form.oninput = () => {
		address.removeAttribute('aria-invalid');
		error.textContent = '';
		save.textContent = action();
	};
	address.onkeydown = event => { if (event.key === 'Enter') save.click(); };
	w.modal(feed ? '编辑订阅' : '导入订阅', [
		form,
		app.status.captureAvailable === false ? notice('neutral', '刷新计划已暂停，仍可手动刷新。') :
			notice('neutral', '订阅只提供节点，不修改本地规则、接管范围或控制端设置。'),
		box('sv-actions sv-footer', btn('取消', () => { address.value = ''; ui.hideModal(); }), save)
	]);
	(feed ? name : address).focus();
}

function confirmRemove(app, revision, feed) {
	w.modal('删除订阅', [
		notice('warn', '确认删除「' + feed.name + '」？', '将同时移除该来源的 ' + feed.count + ' 个节点。请先核对默认代理、固定出口和测速组。'),
		box('sv-actions sv-footer', btn('取消', () => ui.hideModal()), btn('确认删除', () => {
			ui.hideModal();
			app.perform('removeFeed', [revision, feed.id], '已删除订阅及其节点。', true);
		}, 'sv-red', 'trash-2'))
	]);
}

function feedRow(app, feed, filter) {
	const revision = app.status.revision;
	const refresh = btn('手动刷新', () => app.perform('refresh', [revision, feed.id], '节点列表已刷新。', true),
		'sv-plain sv-blue', 'refresh-cw');
	const edit = btn('编辑', () => feedDialog(app, revision, feed), 'sv-plain');
	const remove = btn('删除', () => confirmRemove(app, revision, feed), 'sv-plain sv-red', 'trash-2');
	refresh.disabled = edit.disabled = remove.disabled = !app.canWrite;
	return el('li', { class: 'sv-feed-row' },
		filter(feed.id, [
			el('span', { class: 'sv-feed-name' },
				el('span', { class: 'sv-flex' }, el('strong', {}, feed.name), badge(feed.count + ' 个节点', 'neutral')),
				el('small', { class: 'sv-flex' }, icon('eye-off', 15), '•••• •••• ••••')),
			el('span', { class: 'sv-feed-plan' },
				el('span', { class: 'sv-flex' }, icon('clock-3', 15), scheduleLabel(feed.schedule)),
				el('small', {}, feed.refreshed ? '更新于 ' + w.clock(feed.refreshed, true) : '从未刷新')),
			el('span', { class: 'sv-feed-meta' },
				feed.remaining && el('small', {}, '剩余 ' + feed.remaining),
				feed.expires && el('small', {}, '到期 ' + feed.expires),
				feed.insecure > 0 && el('small', { class: 'sv-red' }, feed.insecure + ' 个节点跳过证书验证'))
		], 'sv-feed-pick'),
		el('div', { class: 'sv-actions', role: 'group', 'aria-label': feed.name }, refresh, edit, remove));
}

function nodePanel(app, names) {
	const state = app.status, current = state.preferredNode || state.settings.selected;
	const sources = state.nodeFeeds || [];
	const summary = el('small', { role: 'status' });
	const grid = box('sv-node-grid');
	const footer = box('sv-between sv-footer');
	const query = w.search('搜索节点名称', value => { app.nodeQuery = value; draw(); }, app.nodeQuery);

	function draw() {
		const choice = app.nodeChoice || current;
		const term = (app.nodeQuery || '').trim().toLowerCase();
		const cards = [];
		state.nodes.forEach((name, index) => {
			if (app.nodeSource !== null && app.nodeSource !== sources[index]) return;
			if (!name.toLowerCase().includes(term)) return;
			const input = el('input', { type: 'radio', name: 'sv-exit', 'aria-label': name, change: () => {
				app.nodeChoice = name;
				updateSelection();
			} });
			input.checked = name === choice;
			input.disabled = !app.canWrite;
			const saved = name === current && badge(state.running ? '当前' : '已保存', 'ok');
			cards.push(el('label', { class: 'sv-node' }, input,
				box('sv-grow', box('sv-flex', el('strong', {}, name), saved)),
				icon('city-' + (index % 8), 104, 'sv-postcard')));
		});
		summary.textContent = (names.get(app.nodeSource) || '手动选择出口') + ' · ' + cards.length + ' 个节点';
		if (!cards.length) cards.push(term ? w.empty('search-x', '没有符合条件的节点') :
			w.empty('server', app.nodeSource === '' ? '暂无手动节点' : app.nodeSource ? '该订阅暂无节点' : '暂无节点',
				!state.nodes.length && app.nodeSource === null && '导入订阅并确认校验结果后，即可在这里选择节点。'));
		grid.replaceChildren(...cards);
		grid.scrollTop = 0;
		updateSelection();
	}

	function updateSelection() {
		const next = app.nodeChoice;
		const changed = next && next !== current;
		const cancel = btn('取消', () => { app.nodeChoice = ''; draw(); });
		const save = btn(state.running ? '确认切换' : '保存选择', () => {
			app.perform('select', [state.revision, next], state.running ? '已切换默认代理节点。' : '已保存', true);
		}, 'sv-primary', state.running ? 'arrow-left-right' : 'check');
		save.disabled = !app.canWrite || !changed;
		footer.replaceChildren(box('sv-grow', box('sv-flex', el('strong', {}, current || '未选择出口'),
			changed && icon('arrow-right', 16), changed && el('strong', { class: 'sv-blue' }, next)),
			el('p', {}, state.running ? '切换只影响新建连接，实际出口请查看实时连接。' : '保存后服务仍处于停用状态。')),
			box('sv-actions', changed && cancel, save));
	}

	const panel = box('sv-card sv-node-panel', box('sv-between sv-pad',
		box('sv-flex', title('默认代理'), summary), state.nodes.length > 0 && query),
		grid, state.nodes.length > 0 && footer);
	draw();
	return { panel, draw };
}

function render(app) {
	const state = app.status, feeds = state.feeds || [], tests = state.tests || [];
	const names = new Map(feeds.map(feed => [feed.id, feed.name]));
	names.set('', '手动节点');
	if (!names.has(app.nodeSource)) app.nodeSource = null;
	const nodes = nodePanel(app, names);
	const filters = new Map();

	// null selects all nodes; the empty string is the daemon's manual source.
	function filter(id, content, cls, label) {
		const button = btn(content, () => {
			filters.get(app.nodeSource).setAttribute('aria-pressed', 'false');
			app.nodeSource = id;
			button.setAttribute('aria-pressed', 'true');
			nodes.draw();
			if (nodes.panel.getBoundingClientRect().top > window.innerHeight - 120)
				nodes.panel.scrollIntoView({ block: 'start' });
		}, cls, null, label);
		button.setAttribute('aria-pressed', String(id === app.nodeSource));
		filters.set(id, button);
		return button;
	}

	const open = btn('导入订阅', () => feedDialog(app, state.revision), 'sv-primary', 'plus');
	open.disabled = !app.canWrite;
	const error = app.subscriptionError || (state.lastError && state.lastError.stage === '订阅更新' && state.lastError.message);
	const failed = app.subscriptionError && names.get(app.lastRefreshId);
	const manual = (state.nodeFeeds || []).filter(id => id === '').length;
	const header = box('sv-card sv-feeds',
		box('sv-between sv-pad sv-sub-header',
			box('sv-flex', stamp('rss', 'orange-bg'), box('',
				box('sv-flex', feeds.length ? title('订阅来源', feeds.length) : title('Clash 兼容订阅'), !app.canWrite && badge('只读', 'neutral')),
				el('p', {}, !feeds.length ? '暂无订阅，导入后地址将隐藏。' : state.captureAvailable === false ?
					'刷新计划已暂停。' + (app.canWrite ? '仍可手动刷新。' : '') : '选择来源，筛选下方节点。'))),
			box('sv-actions',
				(feeds.length > 0 || state.nodes.length > 0) && box('sv-flex sv-feed-filters',
					filter(null, ['全部节点', el('span', {}, state.nodes.length)], 'sv-plain', '全部节点'),
					filter('', ['手动节点', el('span', {}, manual)], 'sv-plain', '手动节点')), open)),
		feeds.length > 0 && error && notice('warn', '刷新失败，保留上次成功导入的节点', failed ? failed + '：' + error : error),
		el('ol', { 'aria-label': '订阅来源' }, feeds.map(feed => feedRow(app, feed, filter))));
	const groups = box('sv-card sv-groups',
		box('sv-pad', title('代理策略组', 1)),
		box('sv-flex sv-pad sv-group', stamp('layers', 'neutral'),
			box('sv-grow', el('strong', {}, '默认代理'), el('p', {}, state.preferredNode || state.settings.selected || '未选择出口')),
			badge('内置'), icon('chevron-right')),
		tests.length > 0 && box('sv-pad sv-tests', title('测速组', tests.length), el('p', {}, '可将非空测速组设为分流出口。仅在应用引用它的配置后进行探测。'),
			tests.map((test, i) => box('sv-between', box('sv-grow', el('strong', {}, test.name || '测速组 ' + (i + 1)),
				test.feedId && names.has(test.feedId) && el('p', {}, names.get(test.feedId))),
				box('sv-flex', test.configured && badge('已用于生效配置', 'info'),
					test.count ? badge(test.count + ' 个节点', 'neutral') : badge('空组', 'warn'))))),
		box('sv-pad sv-stack sv-group-note',
			box('sv-flex', icon('shield-check', 17, 'sv-green'), el('strong', {}, '订阅只提供节点')),
			el('p', {}, '导入或刷新订阅，不会更改本地规则、接管范围或控制端设置。')));
	const tunnel = state.privateTunnel && box('sv-card sv-pad', title('外部隧道'),
		box('sv-between', el('strong', {}, 'Tailscale · tailscale0'),
			state.tailscalePresent ? badge('接口已启用', 'ok') : badge('接口未就绪', 'warn')),
		el('p', {}, '在 iStoreOS 管理客户端及登录。接口就绪不代表远端可达；应用前会校验目标路由。'),
		w.link('rules', '配置私网路径'));
	app.content.replaceChildren(header, box('sv-sub-layout', box('sv-stack', groups, tunnel), nodes.panel));
}

return baseclass.extend({ render });
