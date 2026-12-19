'use strict';
'require baseclass';
'require ui';
'require sailvia.widgets as w';

const { box, el, btn, badge, icon, stamp, title, notice } = w;

function confirmImport(app, info) {
	const send = btn('确认导入', () => {
		ui.hideModal();
		app.perform('import', [info.revision, info.token], '订阅已导入。请选择出口节点。', true);
	}, 'sv-primary', 'download');
	w.modal('校验结果', [
		box('sv-flex', stamp('check', 'ok'), box('', el('strong', {}, '校验通过'),
			el('p', {}, '已找到 ' + info.count + ' 个节点，确认后保存订阅。'))),
		box('sv-summary', [['读取订阅', '已获取'], ['检查格式', 'Clash 兼容'], ['解析节点', info.count + ' 个可导入']]
			.map(([name, value]) => box('sv-between', box('sv-flex', icon('circle-check', 16, 'sv-green'), name), value))),
		box('sv-actions sv-footer', btn('返回修改', () => importDialog(app)), send)
	]);
}

function importDialog(app) {
	const address = el('input', { type: 'url', 'aria-label': '订阅地址', placeholder: 'https://', autocomplete: 'off',
		autocapitalize: 'off', spellcheck: 'false', maxlength: 4096 });
	const error = el('div', { role: 'alert', class: 'sv-red' });
	const inspect = btn('校验订阅', async () => {
		const raw = address.value.trim();
		try {
			const url = new URL(raw);
			if (!/^https:\/\//i.test(raw) || url.protocol !== 'https:' || !url.hostname || url.username || url.password ||
				url.hash || url.port || /\s/.test(raw)) throw new Error();
		} catch (_) {
			address.setAttribute('aria-invalid', 'true');
			error.textContent = '请输入完整的 HTTPS 订阅地址。';
			address.focus();
			return;
		}
		inspect.disabled = address.disabled = true;
		inspect.textContent = '正在校验…';
		error.textContent = '';
		try {
			const info = await app.request('inspect', [app.status.revision, raw]);
			if (!address.isConnected || !address.getClientRects().length) return;
			if (!info.count) throw new Error('订阅中没有可用的节点，请检查订阅内容或更换地址。');
			address.value = '';
			confirmImport(app, info);
		} catch (err) {
			error.replaceChildren(notice('error', '校验失败 · 未保存', err.message));
			inspect.textContent = '重新校验';
			address.disabled = inspect.disabled = false;
		}
	}, 'sv-primary');
	inspect.append(icon('arrow-right', 16));
	address.oninput = () => { address.removeAttribute('aria-invalid'); error.textContent = ''; };
	address.onkeydown = event => { if (event.key === 'Enter') inspect.click(); };
	w.modal('导入订阅', [
		box('sv-flex', stamp('rss', 'orange-bg'), box('', el('strong', {}, 'Clash 兼容订阅'), el('p', {}, '粘贴订阅服务提供的链接。'))),
		box('sv-stack sv-form', w.field('订阅地址', address), error, box('sv-flex sv-muted', icon('lock-keyhole', 15), '保存后默认隐藏完整地址。')),
		notice('neutral', '只导入节点，不修改本地规则、接管范围或控制端设置。'),
		box('sv-actions sv-footer', btn('取消', () => { address.value = ''; ui.hideModal(); }), inspect)
	]);
	address.focus();
}

function nodePanel(app) {
	const state = app.status, current = state.preferredNode || state.settings.selected;
	const grid = box('sv-node-grid');
	const footer = box('sv-between sv-footer');
	const query = w.search('搜索节点名称', value => { app.nodeQuery = value; draw(); }, app.nodeQuery);

	function draw() {
		const choice = app.nodeChoice || current;
		const matches = state.nodes.filter(name => name.toLowerCase().includes((app.nodeQuery || '').trim().toLowerCase()));
		const cards = matches.map(name => {
			const input = el('input', { type: 'radio', name: 'sv-exit', 'aria-label': name, change: () => {
				app.nodeChoice = name;
				updateSelection();
			} });
			input.checked = name === choice;
			input.disabled = !app.canWrite;
			const saved = name === current && badge(state.running ? '当前' : '已保存', 'ok');
			return el('label', { class: 'sv-node' }, input,
				box('sv-grow', box('sv-flex', el('strong', {}, name), saved)),
				icon('city-' + (state.nodes.indexOf(name) % 8), 104, 'sv-postcard'));
		});
		grid.replaceChildren(...(cards.length ? cards : [w.empty('search-x', '没有符合条件的节点')]));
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
		box('sv-flex', title('默认代理'), el('small', {}, '手动选择出口')), state.imported && query),
		state.imported ? grid : box('sv-pad', w.empty('server', '暂无节点', '导入订阅并确认校验结果后，即可在这里选择节点。')),
		state.imported && footer);
	if (state.imported) draw();
	return panel;
}

function render(app) {
	const state = app.status;
	const open = btn(state.imported ? '重新导入' : '导入订阅', () => importDialog(app), state.imported ? '' : 'sv-primary', 'download');
	const refresh = btn('手动刷新', () => app.perform('refresh', [state.revision], '节点列表已刷新。', true), 'sv-primary', 'refresh-cw');
	open.disabled = refresh.disabled = !app.canWrite;
	const error = app.subscriptionError || (state.lastError && state.lastError.stage === '订阅更新' && state.lastError.message);
	const header = box('sv-card sv-pad sv-stack',
		box('sv-between sv-sub-header',
			box('sv-flex', stamp('rss', 'orange-bg'), box('',
				box('sv-flex', title('Clash 兼容订阅'), state.imported && badge('已导入', 'ok')),
				state.imported ? el('p', { class: 'sv-flex' }, '上次成功刷新：' + w.clock(state.refreshed, true),
					state.nodes.length + ' 个节点', icon('eye-off', 15), '•••• •••• ••••') : el('p', {}, '只导入节点，订阅地址保存后默认隐藏。'))),
			box('sv-actions', open, state.imported && refresh)),
		state.imported && error && notice('warn', '刷新失败，保留上次成功导入的节点', error));
	const groups = box('sv-card sv-groups',
		box('sv-pad', title('代理策略组', 1)),
		box('sv-flex sv-pad sv-group', stamp('layers', 'neutral'),
			box('sv-grow', el('strong', {}, '默认代理'), el('p', {}, state.preferredNode || state.settings.selected || '未选择出口')),
			badge('内置'), icon('chevron-right')),
		box('sv-pad sv-stack sv-group-note',
			box('sv-flex', icon('shield-check', 17, 'sv-green'), el('strong', {}, '订阅只提供节点')),
			el('p', {}, '重新导入或刷新订阅，不会更改本地规则、接管范围或控制端设置。')));
	app.content.replaceChildren(header, box('sv-sub-layout', groups, nodePanel(app)));
}

return baseclass.extend({ render });
