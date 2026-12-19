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
	const diff = rules.changeRows(current.settings, next);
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
		app.perform('apply', [current.revision, next]);
	}, 'sv-primary', 'power');
	submit.disabled = !!app.status.conflict || !!app.statusError;
	modal(locked ? '配置预览' : first ? '首次启用与配置应用' : '应用前预览', [
		el('strong', {}, locked ? '测试设备 · 仅预览' : '只接管这台设备'),
		device(app, next.device, locked ? badge('仅预览', 'neutral') : badge('待接管')),
		box('sv-between', el('strong', {}, '待应用配置 v' + data.revision), badge('校验通过', 'ok')),
		box('sv-stack sv-changes', diff.length ? diff : el('p', {}, '沿用当前配置。')),
		el('p', {}, '启用 ' + (next.rules || []).filter(r => r.enabled).length + ' 条规则 · 未匹配时' +
			(next.default === 'proxy' ? '使用默认代理' : '直连') + '。实际出口以实时连接为准。'),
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

function update(app) {
	const state = app.status, locked = state.captureAvailable === false;
	const error = app.statusError;
	const ready = !error && (locked || app.diagnosticLoaded);
	const current = !error && active(state);
	const ip = app.draft.device;
	const picker = app.deviceList;
	const key = JSON.stringify([error, ready, state.conflict, current, ip, state.activeRevision, state.previousRevision,
		state.version, state.enabled, state.lastError, app.draftRevision, app.events]);
	if (key === app.settingsKey) return;
	app.settingsKey = key;
	app.captureCount.replaceChildren(error ? badge('状态未知', 'warn') : badge('已接管 ' + (current ? 1 : 0) + ' 台'));
	app.previewButton.disabled = !ready || !app.canWrite || !!state.conflict || app.draftRevision !== state.revision;
	const warning = error ? notice('error', '暂时无法读取诊断', error) :
		state.conflict ? notice('warn', '接管冲突，无法启用', state.conflict) :
			locked ? notice('neutral', '界面预览 · 接管锁定', '可校验配置，但不会启用接管或执行回滚。') :
				!ready ? el('p', {}, '正在检查接管冲突…') : null;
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
		box('sv-flex', el('small', {}, '当前配置'), el('strong', {}, error ? '未知' : state.activeRevision ? 'v' + state.activeRevision : '未配置'),
			...(current ? [badge('已生效', 'ok')] : [])),
		box('sv-flex', el('small', {}, '核心版本'), el('strong', {}, 'Mihomo ' + (error ? '未知' : state.version || '· 未报告版本'))),
		box('sv-flex sv-muted', icon('info', 16), '停用时只撤销 Sailvia 的流量接管与 DNS 改动。'),
		box('sv-actions', !locked && state.previousRevision > 0 && restore, !locked && state.enabled && stop));
	app.diagnostics.replaceChildren(error ? w.empty('cloud-off', '服务状态未知', '请检查后台服务或稍后重试。') : historyPanel(app), logs(app));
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
	const reset = btn('撤销更改', () => {
		if (app.status.revision !== app.draftRevision) app.resetDraft();
		else app.draft.device = app.status.settings.device;
		app.note('');
		render(app);
	}, '', 'undo-2');
	reset.disabled = !app.canWrite;
	const scope = box('sv-card',
		box('sv-pad', box('sv-flex', title('接管范围'), app.captureCount), el('p', {}, '默认不接管任何设备。首次启用时，请先选一台设备测试。')),
		box('sv-host sv-host-header', el('span', {}), '来源设备', '源 IP', '当前状态'),
		app.deviceList, box('sv-pad sv-stack', w.field('测试设备 IPv4', app.deviceInput), app.scopeMessage),
		box('sv-between sv-footer', el('small', {}, '确认前不会更改接管范围'), box('sv-actions', reset, app.previewButton)));
	app.recovery = box('sv-card sv-pad sv-stack sv-recovery');
	app.diagnostics = box('sv-stack');
	app.content.replaceChildren(box('sv-settings', box('sv-stack', scope, app.recovery), app.diagnostics));
	update(app);
}

return baseclass.extend({ render, update, confirm, disable, result });
