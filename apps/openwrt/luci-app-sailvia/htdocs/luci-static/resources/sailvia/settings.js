'use strict';
'require baseclass';
'require ui';
'require sailvia.widgets as w';
'require sailvia.rules as rules';

const { box, el, btn, title, notice, icon, badge, stamp, clock, modal } = w;
const cancel = () => btn('取消', () => ui.hideModal());
const active = state => state.running && state.enabled && state.activeRevision && state.settings.device;

function disable(app) {
	const revision = app.status.revision;
	modal('停用并撤销接管', [
		notice('warn', '停止 Sailvia，撤销本服务的流量接管与 DNS 改动。', '保留已保存的节点和配置。'),
		box('sv-actions sv-footer', cancel(), btn('确认停用', () => {
			ui.hideModal();
			app.perform('disable', [revision], '服务已停用。');
		}, 'sv-red', 'power'))
	]);
}

function rollback(app) {
	const state = app.status;
	modal('恢复配置 v' + state.previousRevision, [
		notice('warn', '恢复上一份已应用的设备、规则与出口设置。', state.enabled ? '将按恢复后的配置重新接管。' : '恢复后服务仍处于停用状态。'),
		box('sv-actions sv-footer', cancel(), btn('确认回滚', () => {
			ui.hideModal();
			app.perform('rollback', [state.revision], '已恢复配置 v' + state.previousRevision);
		}, 'sv-primary', 'rotate-ccw'))
	]);
}

function device(app, ip, status) {
	return box('sv-flex sv-device', stamp('laptop', 'neutral'),
		box('sv-grow', el('strong', {}, app.hosts[ip] || '测试设备'), el('p', {}, ip)), status);
}

function confirm(app, data) {
	const current = data.current, next = data.proposed;
	const first = !current.enabled;
	const locked = current.captureAvailable === false || app.status.captureAvailable === false;
	const diff = rules.changeRows(current.settings, next, current.tests);
	const submit = btn(first ? '确认启用' : '确认应用', () => {
		if (app.busy || locked || app.statusError || app.status.captureAvailable === false ||
			app.status.revision !== current.revision || app.status.conflict) {
			ui.hideModal();
			app.note('状态或接管范围已变化，请重新校验。', true);
			return;
		}
		submit.disabled = true;
		// The RPC is atomic. A successful preview is not proof of a core load,
		// health check or rollback. Keep these pending until apply returns.
		modal('应用配置', [
			box('sv-flex', stamp('loader-circle', 'info'), box('', el('strong', {}, '正在应用配置 v' + data.revision), el('p', {}, next.device))),
			box('sv-stack', notice('ok', '配置校验与接管冲突预检通过'),
				notice('info', '加载配置与健康检查', '等待服务返回最终结果，请勿重复提交。'))
		]);
		app.perform('apply', [current.revision, next, data.privateToken || '']);
	}, 'sv-primary', 'power');
	submit.disabled = !!app.status.conflict || !!app.statusError;
	modal(locked ? '配置预览' : first ? '首次启用与配置应用' : '应用前预览', [
		el('strong', {}, locked ? '测试设备 · 仅预览' : next.router ? '接管测试设备和路由器本机' : '只接管这台设备'),
		device(app, next.device, locked ? badge('仅预览', 'neutral') : badge('待接管')),
		data.privatePlan && box('sv-stack',
			notice('info', 'Tailscale 私网 · ' + data.privatePlan.peers.length + ' 个设备地址',
				'来源：' + data.privatePlan.sources.join('、') + '。此范围仅用于 Tailscale，不扩大代理或 DNS 接管。'),
			next.downstream && data.privatePlan.sources.length === 1 && notice('warn', '没有发现经该路由器转发的下级子网',
				'有 NAT 时可按路由器 IP 匹配；没有 NAT 时，请确认 iStoreOS 已有经该设备返回子网的路由。'),
			el('details', {}, el('summary', {}, '查看设备地址（含此前已确认的地址）'),
				el('p', {}, data.privatePlan.peers.map(peer => peer.replace(/\/32$/, '')).join('、')))),
		next.router && notice('warn', '路由器本机的 IPv4 TCP / UDP 也会分流', '路由器自身 DNS、局域网连接与入站服务的回复保持原路径。'),
		next.openaiQuic && notice('info', '所选来源的 UDP/443 将进入 Mihomo', '仅识别成功的 OpenAI QUIC 使用现有 OpenAI 出口，其余直连。若选择的是 NAT 网关，其下设备共用此例外。'),
		box('sv-between', el('strong', {}, '待应用配置 v' + data.revision), badge('校验通过', 'ok')),
		next.ports && (next.ports.tcp || next.ports.udpBypass) && notice('neutral', '单设备 IPv4 · DNS 单独处理',
			'TCP：' + (next.ports.tcp || '全部') + '；UDP 旁路：' + (next.ports.udpBypass || '无')),
		box('sv-stack sv-changes', diff.length ? diff : el('p', {}, '沿用当前配置。')),
		el('p', {}, '启用 ' + (next.rules || []).filter(r => r.enabled).length + ' 条规则 · 未匹配时' +
			'使用' + rules.exitName(next.default, current.tests) + '。实际出口以实时连接为准。'),
		locked ? notice('neutral', '界面预览 · 接管锁定，不会应用配置。') :
			notice('info', '其他设备保持原有网络，LuCI 管理访问不参与接管。',
				first ? '校验或健康检查失败时将退出接管。' : '加载失败时将尝试恢复原配置。'),
		box('sv-actions sv-footer', locked ? btn('关闭预览', () => ui.hideModal()) : cancel(), !locked && submit)
	]);
}

function result(app, state, error) {
	const success = !error && active(state) && !app.statusError;
	const failure = state.lastError;
	const text = app.statusError || error || '尚未确认服务状态，请查看诊断。';
	const view = w.link(success ? 'connections' : 'settings', success ? '查看实时连接' : '查看诊断');
	view.onclick = () => ui.hideModal();
	modal('应用配置', [
		success ? notice('ok', '应用成功', '已通过健康检查，配置 v' + state.activeRevision + ' 已生效。') :
			notice('error', failure && failure.stage || '应用未确认', text),
		!app.statusError && active(state) && device(app, state.settings.device, badge('已接管', 'ok')),
		!app.statusError && !state.enabled && el('p', {}, '服务已停用。'),
		box('sv-between sv-footer', btn('关闭', () => ui.hideModal()), view)
	]);
}

function historyPanel(app) {
	const state = app.status, failure = state.lastError;
	const recovered = failure && /已恢复配置 v(\d+)/.exec(failure.message);
	const left = failure && failure.message.includes('已退出接管');
	const ok = !failure && active(state);
	const status = recovered ? badge('已自动回滚', 'ok') : left ? badge('已退出接管', 'warn') :
		failure ? badge(failure.stage, 'warn') : ok && badge('已生效', 'ok');
	const events = [];
	if (failure) events.push(['x', failure.stage, 'error']);
	if (recovered) events.push(['rotate-ccw', '恢复 v' + recovered[1], 'info']);
	if (left) events.push(['power', '退出接管', 'neutral']);
	if (ok) events.push(['check', '配置校验', 'ok'], ['check', '加载配置', 'ok'], ['check', '健康检查', 'ok']);
	const timeline = events.length ? box('sv-timeline', events.map(([glyph, name, tone]) =>
		box('', stamp(glyph, tone), el('small', {}, name)))) : null;
	return box('sv-card sv-pad sv-stack', box('sv-between', box('sv-flex', title('最近一次应用'), status),
		failure && el('small', {}, clock(failure.at, true))), timeline,
		failure ? notice('neutral', '失败原因', failure.message) :
			ok ? el('p', {}, '配置 v' + state.activeRevision + ' 正在运行。实际分流请在实时连接中核对。') :
				w.empty('history', '暂无运行中的配置', '应用结果和恢复信息将在这里显示。'));
}

function logs(app) {
	const failure = app.status.lastError;
	const events = app.events.slice();
	if (failure) events.push({ at: failure.at, message: failure.stage + '：' + failure.message, failed: true });
	events.sort((a, b) => new Date(b.at) - new Date(a.at));
	const lines = events.map(event => [clock(event.at), event.failed ? '失败' : '正常', event.message]);
	const output = el('span', { role: 'status' });
	const copy = btn('复制诊断信息', async () => {
		const report = lines.map(line => line.join('  ')).join('\n');
		try {
			await navigator.clipboard.writeText(report);
			output.textContent = '已复制';
		} catch (_) {
			// Clipboard API is unavailable on HTTP LuCI.
			const area = el('textarea', { readonly: 'readonly', rows: 7, 'aria-label': '脱敏诊断信息' });
			area.value = report;
			modal('复制诊断信息', [area, btn('关闭', () => ui.hideModal())]);
			area.select();
		}
	}, '', 'copy');
	copy.disabled = !lines.length;
	return box('sv-card sv-logs', box('sv-between sv-pad',
		box('sv-flex', title('诊断日志'), badge('已脱敏', 'neutral')), output, copy),
		box('sv-pad', lines.length ? lines.map(([time, level, message]) => box('sv-log', el('small', {}, time),
			el('strong', { class: level === '失败' ? 'sv-red' : 'sv-green' }, level), message)) :
			w.empty('file-text', '暂无诊断记录')),
		box('sv-flex sv-footer', icon('shield-check', 16), '仅显示本页操作记录及服务最近错误，不记录订阅地址和访问目标。'));
}

function failureNeedsRetry(state) {
	return state.lastError && ['停用清理', '启动清理', '运行监控'].includes(state.lastError.stage);
}

function update(app) {
	const state = app.status, locked = state.captureAvailable === false;
	const error = app.statusError;
	const ready = !error && (locked || app.diagnosticLoaded);
	const current = !error && active(state);
	const ip = app.draft.device;
	const picker = app.deviceList;
	const key = JSON.stringify([error, ready, state.conflict, current, ip, state.activeRevision, state.previousRevision,
		state.version, state.enabled, state.lastError, state.revision, state.settings.router, app.draftRevision, app.events]);
	if (key === app.settingsKey) return;
	app.settingsKey = key;
	app.captureCount.replaceChildren(error ? badge('状态未知', 'warn') : badge('已接管 ' + (current ? 1 : 0) + ' 台'));
	app.previewButton.disabled = !ready || !app.canWrite || !!state.conflict || app.draftRevision !== state.revision;
	app.settingsSave.disabled = !!error || !app.canWrite || app.draftRevision !== state.revision;
	const warning = error ? notice('error', '暂时无法读取诊断', error) :
		state.conflict ? notice('warn', '接管冲突，无法启用', state.conflict) :
			locked ? notice('neutral', '界面预览 · 接管锁定', '可校验配置，但不会启用接管或执行回滚。') :
				!ready ? el('p', {}, '正在检查接管冲突…') :
					state.backend === 'fw3' ? el('p', {}, '预览会按所选范围检查实际挂接的防火墙规则。') : null;
	app.scopeMessage.replaceChildren(...(warning ? [warning] : []));
	const hosts = Array.from(new Set([current, ...Object.keys(app.hosts)])).filter(Boolean);
	if (ip && !hosts.includes(ip)) hosts.unshift(ip);
	picker.replaceChildren(...hosts.map(host => {
		const checked = ip === host;
		const radio = el('input', { type: 'radio', name: 'sv-device', 'aria-label': host, change: () => {
			app.deviceInput.value = host;
			app.deviceInput.dispatchEvent(new Event('input'));
		} });
		radio.disabled = !app.canWrite;
		radio.checked = checked;
		return el('label', { class: 'sv-host' }, radio, box('sv-flex', icon('laptop', 17), app.hosts[host] || '设备'),
			host, current === host ? badge('已接管', 'ok') : checked ?
				badge(state.conflict ? '接管冲突' : locked ? '仅预览' : '待接管', state.conflict ? 'warn' : 'info') :
				el('small', {}, '—'));
	}));
	const restore = btn('回滚到 v' + state.previousRevision, () => rollback(app), '', 'rotate-ccw');
	const stop = btn('停用并撤销接管', () => disable(app), 'sv-red', 'power');
	restore.disabled = stop.disabled = !app.canWrite || !!error;
	app.recovery.replaceChildren(title('配置与恢复'),
		box('sv-flex', el('small', {}, '当前配置'), el('strong', {}, error ? '未知' : state.activeRevision ? 'v' + state.activeRevision : state.hasDraft ? '已保存 · 未应用' : '未配置'),
			...(current ? [badge('已生效', 'ok')] : [])),
		app.draft.ports && (app.draft.ports.tcp || app.draft.ports.udpBypass) &&
			box('sv-stack', el('p', {}, 'TCP：' + (app.draft.ports.tcp || '全部') + ' · UDP 旁路：' + (app.draft.ports.udpBypass || '无')),
				el('p', {}, '仅限单设备 IPv4，DNS 单独处理。')),
		box('sv-flex', el('small', {}, '核心版本'), el('strong', {}, 'Mihomo ' + (error ? '未知' : state.version || '· 未报告版本'))),
		box('sv-flex sv-muted', icon('info', 16), '停用时只撤销 Sailvia 的流量接管与 DNS 改动。'),
		box('sv-actions', !locked && state.previousRevision > 0 && restore, !locked && (state.enabled || failureNeedsRetry(state)) && stop));
	app.diagnostics.replaceChildren(error ? w.empty('cloud-off', '服务状态未知', '请检查后台服务或稍后重试。') : historyPanel(app), logs(app));
}

function groupDNSRoutes(routes) {
	const groups = [];
	for (const route of routes) {
		const last = groups[groups.length - 1];
		if (last && last.exit === route.exit) last.matches.push(route.match);
		else groups.push({ exit: route.exit, matches: [route.match] });
	}
	return groups;
}

function searchDNSNode(nodes, exit, onChange, label, readonly) {
	const node = () => exit?.startsWith('node:') ? exit.slice(5) : '';
	const summary = el('summary', { 'aria-label': label, 'aria-disabled': readonly ? 'true' : null });
	const current = () => { summary.textContent = node() ? node() + (nodes.includes(node()) ? '' : '（已不存在）') : '选择固定节点'; };
	const list = box('sv-dns-node-list');
	const result = el('small', { role: 'status' });
	const query = el('input', { type: 'search', 'aria-label': '搜索节点名称', placeholder: '搜索节点名称', autocomplete: 'off', input: draw });
	const picker = el('details', { class: 'sv-dns-node-picker' }, summary,
		box('sv-stack sv-dns-node-panel', query, result, list));
	function choose(name) {
		exit = 'node:' + name;
		current();
		picker.open = false;
		summary.focus();
		onChange(exit);
	}
	function draw() {
		const term = query.value.trim().toLowerCase();
		const matches = nodes.filter(name => name.toLowerCase().includes(term));
		const visible = matches.slice(0, 40);
		if (!term && nodes.includes(node()) && !visible.includes(node())) visible.unshift(node());
		result.textContent = !visible.length ? '没有匹配的节点' :
			matches.length > visible.length ? '显示 ' + visible.length + ' / ' + matches.length + ' 个节点，输入更多关键词可缩小范围' : visible.length + ' 个节点';
		list.replaceChildren(...visible.map(name => el('button', { type: 'button', class: 'sv-dns-node-option',
			'aria-pressed': String(name === node()), click: () => choose(name) }, name)));
	}
	summary.addEventListener('click', event => {
		event.preventDefault();
		if (readonly) return;
		picker.open = !picker.open;
		if (picker.open) {
			query.value = '';
			draw();
			query.focus();
		}
	});
	picker.addEventListener('keydown', event => {
		if (event.key === 'Escape' && picker.open) {
			event.preventDefault();
			picker.open = false;
			summary.focus();
		} else if (event.target === query && event.key === 'ArrowDown' && list.firstElementChild) {
			event.preventDefault();
			list.firstElementChild.focus();
		}
	});
	picker.addEventListener('focusout', event => {
		if (event.relatedTarget && !picker.contains(event.relatedTarget)) picker.open = false;
	});
	current();
	return picker;
}

function dnsEditor(app) {
	const d = app.draft.dns || {};
	const groups = groupDNSRoutes(d.routes || []);
	const lines = area => area.value.split('\n').map(t => t.trim()).filter(Boolean);
	const sync = () => {
		// Only adjacent rows sharing an exit are combined in the editor. Never
		// sort selectors or merge across another group: first match wins.
		const routes = groups.filter(g => g.exit || g.matches.length)
			.flatMap(g => (g.matches.length ? g.matches : ['']).map(match => ({ match, exit: g.exit })));
		const nodeResolvers = lines(nodeDNS).map(line => {
			const sep = line.indexOf('=');
			return sep < 0 ? { match: line, resolver: '' } :
				{ match: line.slice(0, sep).trim(), resolver: line.slice(sep + 1).trim() };
		});
		const next = { direct: direct.value.trim(), remote: remote.value.trim(), viaProxy: via.checked,
			directFor: lines(policy), hosts: lines(hosts), routes, nodeResolvers };
		if (!next.direct && !next.remote && !next.viaProxy && !next.directFor.length && !next.hosts.length && !next.routes.length && !next.nodeResolvers.length) delete app.draft.dns;
		else app.draft.dns = next;
		app.dirty = true;
	};
	const text = (label, value, hint) => el('input', { type: 'text', 'aria-label': label,
		value: value || '', placeholder: hint, spellcheck: 'false', autocomplete: 'off', input: sync });
	const area = (label, value, hint) => el('textarea', { 'aria-label': label, rows: 3,
		placeholder: hint, spellcheck: 'false', input: sync }, (value || []).join('\n'));
	const direct = text('直连 DNS', d.direct, 'system');
	const remote = text('远端 DoH', d.remote, 'https://resolver.example/dns-query');
	const via = el('input', { type: 'checkbox', change: sync });
	via.checked = !!d.viaProxy;
	const policy = area('直连 DNS 匹配', d.directFor, '+.example.test\ngeosite:cn');
	const hosts = area('静态解析', d.hosts, 'host.example.test=192.0.2.1');
	const nodeDNS = area('节点服务器 DNS', (d.nodeResolvers || []).map(r => r.match + '=' + r.resolver),
		'+.servers.example.test=192.0.2.53:5353');
	const pinned = box('sv-stack');
	const nodes = app.status.nodes || [];
	const addGroup = btn('新增出口组', () => {
		groups.push({ exit: '', matches: [] });
		drawGroups();
		pinned.querySelector('.sv-dns-route:last-child textarea')?.focus();
	}, 'sv-blue', 'plus');
	addGroup.disabled = !app.canWrite;
	function drawGroups() {
		pinned.replaceChildren(...groups.map((route, i) => {
			const label = '出口组 ' + (i + 1);
			const matches = el('textarea', { 'aria-label': label + '的匹配条件', rows: 3,
				placeholder: 'geosite:example\n+.example.test', spellcheck: 'false', input: () => { route.matches = lines(matches); sync(); } }, route.matches.join('\n'));
			const remove = btn('删除', () => {
				groups.splice(i, 1);
				drawGroups();
				sync();
				addGroup.focus();
			}, 'sv-red sv-plain', null, '删除' + label);
			matches.disabled = remove.disabled = !app.canWrite;
			return box('sv-dns-route sv-stack', box('sv-between', el('strong', {}, label), remove),
				box('sv-form', w.field('匹配条件 · 每行一项', matches), box('sv-field', el('span', {}, '固定出口'),
					searchDNSNode(nodes, route.exit, exit => { route.exit = exit; sync(); }, label + '的固定出口', !app.canWrite))));
		}));
	}
	drawGroups();
	for (const field of [direct, remote, via, policy, hosts, nodeDNS]) field.disabled = !app.canWrite;
	return box('sv-card sv-pad sv-stack', title('DNS 分流'),
		el('p', {}, '只影响接管设备的 DNS。未匹配的请求使用远端 DoH；留空时沿用直连 DNS。'),
		box('sv-form', w.field('直连 DNS', direct), w.field('远端 DoH', remote),
			el('label', { class: 'sv-flex' }, via, '远端 DoH 走默认代理'),
			w.field('直连 DNS 匹配 · 每行一项', policy), w.field('静态解析 · 每行一项', hosts)),
		box('sv-stack', box('sv-between', el('strong', {}, '固定出口 DoH'), addGroup), pinned,
			el('small', {}, '按组依次匹配查询域名或 GeoSite。一组可填多条匹配，共用一个出口；未命中时继续检查直连 DNS。')),
		w.field('节点服务器 DNS · 每行「匹配=IPv4[:端口]」', nodeDNS),
		el('small', {}, '仅用于解析代理节点的服务器地址，不改变网站的 DNS 分流。解析器必须能独立直连，不可指向 Sailvia 自己的监听。'),
		box('sv-actions', app.settingsSave));
}

function render(app) {
	const locked = app.status.captureAvailable === false;
	app.settingsKey = null;
	app.captureCount = box('');
	app.deviceList = box('sv-hosts');
	app.scopeMessage = box('sv-scope-message');
	app.deviceInput = el('input', { type: 'text', inputmode: 'decimal', value: app.draft.device, placeholder: '填写测试设备 IPv4 地址',
		'aria-label': '测试设备 IPv4', input: ev => {
			app.draft.device = ev.target.value.trim();
			app.dirty = true;
			update(app);
		} });
	app.deviceInput.disabled = !app.canWrite;
	app.previewButton = btn(locked ? '预览配置' : '预览并应用', () => app.preview(), 'sv-primary');
	app.settingsSave = btn('保存草稿', () => app.perform('saveDraft', [app.draftRevision,
		JSON.parse(JSON.stringify(app.draft))], '已保存草稿，未应用到网络。'), 'sv-blue');
	const router = el('input', { type: 'checkbox', change: ev => {
		if (ev.target.checked) app.draft.router = true;
		else delete app.draft.router;
		app.dirty = true;
	} });
	router.checked = !!app.draft.router;
	router.disabled = !app.canWrite;
	const offerOpenAIQUIC = app.draft.openaiQuic || (app.status.protocolRules && app.draft.ports?.udpBypass?.split(',').includes('443'));
	const openaiQuic = el('input', { type: 'checkbox', change: ev => {
		if (ev.target.checked) app.draft.openaiQuic = true;
		else delete app.draft.openaiQuic;
		app.dirty = true;
	} });
	openaiQuic.checked = !!app.draft.openaiQuic;
	openaiQuic.disabled = !app.canWrite || (!app.status.protocolRules && !openaiQuic.checked);
	const deviceType = w.select([['host', '普通设备'], ['router', '下级路由器']],
		app.draft.downstream ? 'router' : 'host', ev => {
			if (ev.target.value === 'router') app.draft.downstream = true;
			else delete app.draft.downstream;
			app.dirty = true;
		}, '来源设备类型');
	deviceType.disabled = !app.canWrite;
	const reset = btn('撤销更改', () => {
		app.resetDraft();
		app.note('');
		render(app);
	}, '', 'undo-2');
	reset.disabled = !app.canWrite;
	const scope = box('sv-card',
		box('sv-pad', box('sv-flex', title('接管范围'), app.captureCount), el('p', {}, '默认不接管任何设备。首次启用时，请先选一台设备测试。')),
		box('sv-host sv-host-header', el('span', {}), '来源设备', '源 IP', '当前状态'),
		app.deviceList, box('sv-pad sv-stack', w.field('测试设备 IPv4', app.deviceInput),
			app.status.privateTunnel && box('sv-stack', w.field('来源设备类型', deviceType),
				el('p', {}, '下级路由器：仅对 Tailscale 私网路径，从 iStoreOS 已有路由中识别下级子网。')),
			el('label', { class: 'sv-flex' }, router, '同时接管路由器本机 IPv4'),
			offerOpenAIQUIC && box('sv-stack', el('label', { class: 'sv-flex' }, openaiQuic, 'OpenAI QUIC 分流'),
				el('p', {}, '仅对所选 IPv4 来源生效。需要启用适用的 OpenAI 代理规则；其他 UDP/443 经 Mihomo 后仍直连。')),
			app.status.running && app.status.settings.router && badge('本机接管已启用', 'warn'), app.scopeMessage),
		box('sv-between sv-footer', el('small', {}, '确认前不会更改接管范围'), box('sv-actions', reset, app.previewButton)));
	app.recovery = box('sv-card sv-pad sv-stack sv-recovery');
	app.diagnostics = box('sv-stack');
	app.content.replaceChildren(box('sv-settings', box('sv-stack', scope, dnsEditor(app), app.recovery), app.diagnostics));
	update(app);
}

return baseclass.extend({ render, update, confirm, disable, result });
