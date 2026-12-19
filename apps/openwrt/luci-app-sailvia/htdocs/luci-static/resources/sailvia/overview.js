'use strict';
'require baseclass';
'require sailvia.widgets as w';
'require sailvia.rules as rules';

const { el, box, icon, badge, stamp, title, link, clock, elapsed } = w;

function metrics(status) {
	const active = status.running && status.enabled && !!status.activeRevision && status.settings.device;
	const stats = [
		['clock-3', '运行时长', status.running ? elapsed(status.started) : '未运行'],
		['monitor-smartphone', '接管设备', active ? '1' : '0', el('small', {}, '台')],
		['file-check-2', '当前配置', status.activeRevision ? 'v' + status.activeRevision : status.hasDraft ? '已保存 · 未应用' : '未配置',
			status.running && status.activeRevision && badge('已生效', 'ok')],
		['cpu', '代理核心', 'Mihomo', status.version && el('small', {}, status.version)]
	];
	return el('section', { class: 'sv-card sv-metrics', 'aria-label': '运行状态' },
		box('sv-measures', stats.map(([glyph, label, value, suffix]) =>
			box('sv-measure', box('sv-flex', icon(glyph), label), box('sv-value', value, suffix)))));
}

function recent(failure) {
	return box('sv-card sv-pad sv-recent',
		box('sv-between', title('最近错误'), link('settings', '查看诊断')),
		failure ? box('sv-stack', box('sv-flex', icon('triangle-alert', 18, 'sv-orange'),
			el('strong', {}, failure.stage), el('small', { class: 'sv-end' }, clock(failure.at, true))),
			w.notice('warn', failure.message)) :
			w.empty('circle-check', '暂无错误记录', '出现错误时，可在这里查看原因。'));
}

function onboarding(app) {
	const state = app.status;
	const locked = state.captureAvailable === false;
	const steps = [
		['准备节点', state.imported ? (state.feeds || []).length + ' 条订阅 · 共 ' + state.nodes.length + ' 个节点' : '添加订阅，按来源管理节点。',
			'subscriptions', state.imported ? '查看订阅' : '导入订阅', state.imported],
		['选择出口', '为默认代理手动选择一个出口节点。', 'subscriptions', '选择节点', !!state.preferredNode],
		['配置分流规则', (state.hasDraft ? '已保存 ' + new Set(app.draft.rules.map((r, i) => r.source || i)).size + ' 组，查看匹配条件与出口。' : '确认规则优先级，设置未匹配时直连或代理。'), 'rules', '编辑规则', app.draft.rules.length > 0 || app.draft.default !== 'direct'],
		['选择测试设备', locked ? '填写源 IP，预览配置。此版本不会接管流量。' : '确认源 IP，通过接管冲突检查后再手动启用。', 'settings', '设置范围', false]
	];
	const next = steps.findIndex(step => !step[4]);
	const guide = box('sv-card sv-guide',
		title(locked ? '先查看首版工作流程' : '先用一台设备验证分流'),
		el('p', {}, locked ? '当前为界面预览，可配置并校验规则，不会改变现有网络。' :
			'默认不接管任何设备。完成以下设置后，你可以在实时连接中核对实际出口。'),
		el('ol', { class: 'sv-steps' }, steps.map(([name, desc, tab, action, done], index) => {
			const entry = link(tab, action, 'chevron-right');
			if (next === index) {
				entry.className = 'sv-button sv-primary';
				entry.replaceChildren(icon(index ? 'arrow-right' : 'download', 16), action);
			}
			return el('li', { class: next === index ? 'sv-step-active' : '' },
				badge(done ? icon('check', 16) : index + 1, done ? 'ok' : 'info'),
				box('', el('strong', {}, name), el('p', {}, desc)), entry);
		})));
	const preview = box('sv-card sv-pad sv-intro-feed', title('实时连接', app.feed.state === 'unavailable' ? null : 0),
		box('sv-diagram sv-dots', ...['laptop', 'split', 'navigation'].map(glyph =>
			el('span', { class: 'sv-station' }, icon(glyph, glyph === 'split' ? 30 : 21)))),
		el('strong', {}, app.feed.state === 'unavailable' ? '核心暂不可用' : '暂无接管流量'),
		el('p', {}, '仅显示经过 Sailvia 的连接。', el('br', {}), '可在这里查看命中规则和实际出口。'));
	const hints = [
		['shield-check', 'sv-green', '只接管选中设备与明确勾选的路由器本机，不改变 LuCI 管理通道。'],
		['circle-x', 'sv-red', '检测到其他透明代理接管冲突时，会阻止启用。'],
		['rotate-ccw', 'sv-blue', '首次启动或健康检查失败时，会退出接管，恢复原有网络。']
	];
	return box('sv-guide-layout', guide, box('sv-stack', preview,
		box('sv-card sv-pad sv-tips', title('启用前须知'),
			hints.map(([glyph, tone, tip]) => el('p', {}, icon(glyph, 18, tone), tip))),
		state.lastError && recent(state.lastError)));
}

function shortcuts(app) {
	const current = app.status, settings = current.settings;
	const count = (settings.rules || []).filter(rule => rule.enabled).length;
	const items = [
		['rss', 'orange-bg', '订阅与节点', current.imported ? (current.feeds || []).length + ' 条订阅 · ' + current.nodes.length + ' 个节点' : '未导入订阅', 'subscriptions', '选择出口'],
		['list-ordered', 'info', '分流规则', '已启用 ' + count + ' 条规则，未命中时使用' + rules.exitName(settings.default, current.tests), 'rules', '编辑规则'],
		['laptop', 'violet', '接管范围', current.running ? '仅接管 ' + (app.hosts[settings.device] || settings.device) + '，其他设备保持原网络' : '当前未接管设备', 'settings', '调整范围']
	];
	return box('sv-card sv-pad sv-shortcuts', title('快捷入口'), items.map(([glyph, tone, label, desc, tab, action]) =>
		box('sv-shortcut', stamp(glyph, tone), box('sv-grow', el('strong', {}, label), el('p', {}, desc)), link(tab, action, 'chevron-right'))));
}

return baseclass.extend({
	render(app) {
		const active = document.activeElement;
		const focus = app.content.contains(active) && active.hash;
		const state = app.status, feed = app.feed;
		const row = feed.state === 'fresh' && feed.rows[0];
		if (app.statusError) {
			app.content.replaceChildren(box('sv-card sv-pad', w.empty('cloud-off', '暂时无法读取状态', app.statusError)));
			return;
		}
		const blocks = [metrics(state)];
		if (!state.activeRevision) blocks.push(onboarding(app));
		else {
			blocks.push(box('sv-card sv-pad sv-live',
				box('sv-between', title('实时连接', feed.state === 'fresh' ? feed.rows.length : null), link('connections', '查看全部连接')),
				row ? box('', box('sv-between sv-sample', w.target(row), w.traffic(row)), w.path(row, app.hosts)) : app.feedEmpty(false)),
				box('sv-lower', shortcuts(app), recent(state.lastError)));
		}
		app.content.replaceChildren(...blocks);
		if (focus) {
			const same = [...app.content.querySelectorAll('a')].find(a => a.hash === focus && a.textContent === active.textContent);
			if (same) same.focus({ preventScroll: true });
		}
	}
});
