'use strict';
'require baseclass';
'require sailvia.widgets as w';

const { box, el, btn, badge, title, icon, select, field, notice } = w;
const kinds = [
	['SRC-IP-CIDR', '来源 IPv4 / CIDR'], ['DOMAIN', '完整域名'], ['DOMAIN-SUFFIX', '域名后缀'],
	['IP-CIDR', '目标网段（IPv4）'], ['GEOSITE', '站点分类（GeoSite）'], ['GEOIP', '地理位置（GeoIP）']
];
const targets = [['direct', '直连'], ['proxy', '默认代理']];
const exits = targets.concat([['off', '未分配（关闭）']]);
function speedChoices(tests = []) {
	return tests.filter(t => t.id && t.count > 0).map(t => ['test:' + t.id, '测速 · ' + t.name]);
}
const label = (target, tests = []) => target && target.startsWith('node:') ? '固定 · ' + target.slice(5) :
	exits.concat(speedChoices(tests)).find(([value]) => value === target)?.[1] ||
	(target && target.startsWith('test:') ? '测速组 · ' + (tests.length ? '不可用' : '按选组') : '未知出口');
const number = i => String(i + 1).padStart(2, '0');
function conditional(rule, protocolRules) {
	if ((rule.inbound && rule.inbound !== 'tproxy') || (rule.network && !['tcp', 'udp', 'tcp,udp'].includes(rule.network))) return true;
	if (!rule.protocol) return !!rule.limited && rule.kind !== 'IP-CIDR6';
	const names = rule.protocol.trim().split(/\s+/);
	return !protocolRules || names.length > 3 || new Set(names).size !== names.length || names.some(n => !['http', 'tls', 'quic'].includes(n));
}
const limited = (rule, protocolRules) => rule.kind === 'IP-CIDR6' || conditional(rule, protocolRules);

// Ranges refer to the original flat draft. Names need not be unique; combining
// non-adjacent matches would change which rule wins.
function ruleGroups(items) {
	const groups = [];
	items.forEach((rule, start) => {
		const last = groups[groups.length - 1];
		if (rule.source && last && last.rules[0].source === rule.source && last.rules[0].exit === rule.exit)
			last.rules.push(rule);
		else groups.push({ start, rules: [rule] });
	});
	return groups;
}

// Persist manual switches separately while a whole group is unassigned.
function setExit(rule, exit, restricted) {
	if (exit === 'off' && rule.exit !== 'off' && !rule.enabled) rule.paused = true;
	if (exit === 'off' || restricted(rule)) rule.enabled = false;
	else if (rule.exit === 'off') rule.enabled = !rule.paused;
	if (exit !== 'off') delete rule.paused;
	rule.exit = exit;
}

function conditions(rule) {
	return [rule.protocol && '协议 ' + rule.protocol, rule.inbound && '入站 ' + rule.inbound,
		rule.network && '网络 ' + rule.network].filter(Boolean).join(' · ');
}

function matchSummary(rules, open, protocolRules) {
	const tags = [], notes = new Set();
	let domains = 0, ipv4 = 0, ipv6 = 0;
	for (const rule of rules) {
		if (rule.kind === 'GEOSITE' || rule.kind === 'GEOIP')
			tags.push(badge((rule.kind === 'GEOSITE' ? 'GeoSite · ' : 'GeoIP · ') + rule.value, rule.kind === 'GEOSITE' ? 'info' : 'violet'));
		else if (rule.kind === 'IP-CIDR6') ipv6++;
		else if (rule.kind === 'DOMAIN' || rule.kind === 'DOMAIN-SUFFIX') domains++;
		else ipv4++;
		if (conditions(rule) || conditional(rule, protocolRules))
			notes.add((conditions(rule) || '附加条件') + (conditional(rule, protocolRules) ? ' · 仅保留' : ''));
	}
	const counts = [domains && '域名 ' + domains, ipv4 && 'IPv4 CIDR ' + ipv4,
		ipv6 && 'IPv6 CIDR ' + ipv6 + '（仅保留）'].filter(Boolean);
	return box('sv-rule-summary', tags,
		rules.length === 1 && !tags.length && btn(rules[0].value || '待填写', open, 'sv-rule-value'),
		counts.length > 0 && el('small', {}, counts.join(' · ')),
		...Array.from(notes, note => el('small', {}, note)));
}

function changeRows(current, draft, tests = []) {
	const rows = [];
	function add(name, before, after) {
		if (before !== after) rows.push(box('sv-change', el('strong', { class: 'sv-blue' }, name),
			el('span', {}, before || '—'), icon('arrow-right', 14), el('strong', {}, after || '—')));
	}
	add('设备', current.device, draft.device);
	add('设备类型', current.downstream ? '下级路由器' : '普通设备', draft.downstream ? '下级路由器' : '普通设备');
	add('Tailscale 私网', current.tailscale ? '自动识别设备' : '关闭', draft.tailscale ? '自动识别设备' : '关闭');
	add('出口', current.selected, draft.selected);
	add('默认策略', label(current.default, tests), label(draft.default, tests));
	add('路由器本机', current.router ? '接管' : '不接管', draft.router ? '接管' : '不接管');
	add('OpenAI QUIC 分流', current.openaiQuic ? '启用' : '关闭', draft.openaiQuic ? '启用' : '关闭');
	if (JSON.stringify(current.dns ?? null) !== JSON.stringify(draft.dns ?? null))
		add('DNS', current.dns?.remote ? '分流' : '直连', draft.dns?.remote ? '分流（已调整）' : '直连（已调整）');
	const old = current.rules || [];
	const description = r => r && (r.source ? r.source + ' · ' : '') + (r.enabled ? '' : '已停用 · ') + r.kind + ' ' + r.value + (conditions(r) ? ' · ' + conditions(r) : '') + ' → ' + label(r.exit, tests);
	for (let i = 0; i < Math.max(old.length, draft.rules.length); i++) {
		const a = old[i], b = draft.rules[i];
		const onlyValue = a && b && a.source === b.source && a.exit === b.exit && a.enabled === b.enabled && a.kind === b.kind && conditions(a) === conditions(b);
		add('#' + number(i), onlyValue ? a.value : description(a), onlyValue ? b.value : description(b));
	}
	return rows;
}

function render(app) {
	const items = app.draft.rules;
	const groups = ruleGroups(items);
	const grouped = items.some(rule => rule.source);
	const active = groups.findIndex(group => group.rules.includes(items[app.ruleIndex]));
	const readonly = !app.canWrite;
	const tests = app.status.tests || [];
	const protocolRules = app.status.protocolRules === true;
	const restricted = rule => limited(rule, protocolRules);
	const exitLabel = value => label(value, tests);
	const list = box('sv-table');
	const right = box('sv-stack');
	const summary = box('sv-card');
	const fallback = box('sv-between sv-fallback sv-wrap');
	const priority = box('sv-between');
	const failed = app.ruleError && items[app.ruleError.index];
	const search = w.search(grouped ? '搜索组名、匹配值或出口' : '搜索匹配值或策略', value => {
		app.ruleQuery = value;
		drawTable();
		drawPriority();
	}, app.ruleQuery);
	let dragIndex;
	const add = btn(grouped ? '新增分流组' : '新增规则', () => {
		if (readonly || items.length >= 512) return;
		const rule = { kind: 'DOMAIN-SUFFIX', value: '', exit: 'direct', enabled: true };
		if (grouped) {
			rule.source = '新分流组';
			for (let n = 2; items.some(r => r.source === rule.source); n++) rule.source = '新分流组 ' + n;
		}
		items.push(rule);
		app.ruleQuery = '';
		app.dirty = true;
		edit(items.length - 1, true, grouped ? '.sv-rule-name' : undefined);
	}, 'sv-primary', 'plus');
	add.disabled = readonly || items.length >= 512;

	const save = btn('保存规则', async () => {
		if (readonly || app.busy || app.ruleError) return;
		if (app.status.revision !== app.draftRevision)
			return app.note('配置已更新，请放弃旧草稿后再保存。', true);
		const layout = app.content.querySelector('.sv-rule-layout');
		layout.inert = true;
		try {
			await app.perform('saveDraft', [app.draftRevision, JSON.parse(JSON.stringify(app.draft))], '已保存规则，未应用到网络。');
		} finally {
			layout.inert = false;
		}
	}, 'sv-blue');

	function edit(index, isNew = false, focus = '.sv-editor input[aria-label="匹配值"]') {
		const previous = groups[active]?.start;
		app.ruleIndex = index;
		app.ruleBackup = isNew || index == null ? null : { ...items[index] };
		render(app);
		if (index == null) {
			app.content.querySelector('[data-index="' + previous + '"] .sv-rule-value')?.focus();
			return;
		}
		const input = app.content.querySelector(focus);
		const target = input && !input.disabled ? input : app.content.querySelector('.sv-editor button');
		target?.focus();
		if (isNew) input?.select();
	}

	function markDirty(...edited) {
		app.dirty = true;
		if (!app.ruleError) return;
		const index = items.indexOf(failed);
		if (index < 0 || edited.includes(failed)) {
			app.ruleError = null;
			right.querySelector('[aria-invalid=true]')?.removeAttribute('aria-invalid');
			const error = right.querySelector('[role=alert]');
			if (error) error.textContent = '';
		} else if (index !== app.ruleError.index) {
			app.ruleError.index = index;
			app.ruleError.message = app.ruleError.message.replace(/第\s*\d+\s*条规则/, '第 ' + (index + 1) + ' 条规则');
		}
	}

	function changed(...edited) {
		markDirty(...edited);
		drawTable();
		drawPreview();
	}

	function drawPriority() {
		if (active < 0) return;
		const up = btn('', () => move(active, active - 1), 'sv-plain', 'arrow-up', '上移');
		const down = btn('', () => move(active, active + 1), 'sv-plain', 'arrow-down', '下移');
		up.disabled = readonly || !active || !!app.ruleQuery;
		down.disabled = readonly || active === groups.length - 1 || !!app.ruleQuery;
		priority.replaceChildren(el('small', {}, app.ruleQuery ? '清除搜索后可调整顺序' : grouped ? '调整整组优先级' : '调整优先级'), box('sv-flex', up, down));
	}

	function move(from, to) {
		if (readonly || !Number.isInteger(from) || !groups[from] || !groups[to] || from === to || app.ruleQuery) return;
		const editing = items[app.ruleIndex];
		const order = groups.slice();
		order.splice(to, 0, order.splice(from, 1)[0]);
		items.splice(0, items.length, ...order.flatMap(group => group.rules));
		if (editing) app.ruleIndex = items.indexOf(editing);
		markDirty();
		render(app);
		app.content.querySelectorAll('.sv-grab')[to]?.focus();
	}

	function toggleFor(rule, index, onChange) {
		const toggle = btn('', () => {
			if (onChange) {
				toggle.setAttribute('aria-checked', String(!rule.enabled));
				return onChange(!rule.enabled);
			}
			rule.enabled = !rule.enabled;
			changed(rule);
			list.querySelector('[data-index="' + index + '"] .sv-toggle')?.focus({ preventScroll: true });
		}, 'sv-toggle', null, '启用规则 ' + number(index));
		toggle.setAttribute('role', 'switch');
		toggle.setAttribute('aria-checked', String(rule.enabled));
		toggle.disabled = readonly || restricted(rule) || rule.exit === 'off';
		return toggle;
	}

	function drawTable() {
		const query = (app.ruleQuery || '').trim().toLowerCase();
		const rows = groups.map(({ start, rules }, i) => {
			const offset = rules.findIndex(rule => [rule.kind, rule.value, rule.source, conditions(rule), exitLabel(rule.exit)]
				.join(' ').toLowerCase().includes(query));
			if (offset < 0) return null;
			const current = active === i;
			const rule = rules[0];
			const invalid = app.ruleError && rules.includes(items[app.ruleError.index]);
			const open = () => edit(invalid ? app.ruleError.index : start + offset, false,
				rules.length > 1 && !invalid ? '.sv-rule-members' : undefined);
			const handle = btn('', null, 'sv-plain sv-grab', 'grip-vertical', '拖动或用上下键移动' + (grouped ? '分流组 ' : '规则 ') + number(i));
			handle.draggable = !readonly && !app.ruleQuery;
			handle.disabled = !handle.draggable;
			handle.ondragstart = ev => {
				dragIndex = i;
				ev.dataTransfer.setData('text/plain', String(i));
				ev.dataTransfer.effectAllowed = 'move';
			};
			handle.ondragend = () => { dragIndex = null; };
			handle.onkeydown = ev => {
				if (!['ArrowUp', 'ArrowDown'].includes(ev.key)) return;
				ev.preventDefault();
				move(i, i + (ev.key === 'ArrowUp' ? -1 : 1));
			};
			const enabled = rules.filter(r => r.enabled).length;
			const row = el('tr', { class: current ? 'sv-selected' : enabled ? '' : 'sv-inactive', 'data-index': start },
				el('td', {}, handle), el('td', {}, number(i)),
				el('td', {}, rule.source ? btn(rule.source, open, 'sv-rule-value') : badge(rule.kind, current ? 'info' : 'neutral')),
				el('td', {}, rule.source ? matchSummary(rules, open, protocolRules) : btn(rule.value || '待填写', open, 'sv-rule-value'),
					invalid && icon('circle-alert', 15, 'sv-red')),
				el('td', {}, box('sv-flex', rule.exit === 'off' ? icon('power', 16, 'sv-muted') :
					rule.exit !== 'direct' ? icon('layers', 16, 'sv-blue') : icon('arrow-right', 16, 'sv-green'),
					el('span', { class: 'sv-rule-exit', title: exitLabel(rule.exit) }, exitLabel(rule.exit)))),
				el('td', {}, rules.length === 1 ? toggleFor(rule, start) :
					el('small', { title: '已启用 ' + enabled + ' 条，共 ' + rules.length + ' 条' }, enabled + '/' + rules.length)),
				el('td', {}, btn('', open, 'sv-plain', 'ellipsis', (grouped ? '编辑分流组 ' : '编辑规则 ') + number(i))));
			if (grouped) row.onclick = ev => { if (!ev.target.closest('button')) open(); };
			row.ondragover = ev => { if (dragIndex != null) ev.preventDefault(); };
			row.ondrop = ev => { ev.preventDefault(); move(dragIndex, i); };
			return row;
		}).filter(Boolean);
		const headers = grouped ? ['', '顺序', '名称', '匹配', '指定出口', '启用', ''] : ['', '优先级', '规则类型', '匹配值', '出站策略', '启用', ''];
		list.replaceChildren(rows.length ? el('table', { class: grouped ? 'sv-rule-table sv-rule-groups' : 'sv-rule-table' },
			el('thead', {}, el('tr', {}, headers.map(name => el('th', {}, name)))),
			el('tbody', {}, rows)) : w.empty(query ? 'search-x' : 'list-ordered', query ? '没有匹配的规则' : '尚未添加分流规则',
				query ? '换一个匹配值或策略试试。' : '添加规则前，所有接管的连接都将使用默认策略。'));
	}

	function drawPreview() {
		const diff = changeRows(app.status.settings, app.draft, tests);
		const locked = app.status.captureAvailable === false;
		const apply = btn(locked ? '预览配置' : '应用变更', () => app.preview(), 'sv-primary');
		save.disabled = apply.disabled = readonly || !!app.ruleError || app.status.revision !== app.draftRevision;
		summary.replaceChildren(box('sv-pad sv-stack', title('应用前预览', diff.length + ' 项变更'),
			diff.length ? box('sv-stack sv-changes', diff) : el('p', {}, '暂无配置变更。'),
			app.ruleError && notice('error', '校验未通过，请先修正规则 #' + number(app.ruleError.index) + '。')),
			box('sv-between sv-footer', el('small', {}, locked ? '接管已锁定' :
				app.status.activeRevision ? '确认前保持 v' + app.status.activeRevision : '确认前不接管设备'), apply));
	}

	function editor() {
		const { start, rules } = groups[active];
		const first = rules[0];
		const named = !!first.source;
		const fields = box('');
		const actions = box('sv-between sv-footer');

		// Keep the listbox and the (potentially long) node picker mounted while
		// stepping through matches. Only the current match needs fresh controls.
		const describe = (r, n) => number(n) + ' · ' + (restricted(r) ? '仅保留 · ' : !r.enabled ? '已停用 · ' : '') +
			r.kind + ' · ' + (r.value || '待填写');
		const members = rules.length > 1 && select(rules.map((r, n) => [String(start + n), describe(r, n)]),
			String(app.ruleIndex), ev => {
				app.ruleIndex = Number(ev.target.value);
				app.ruleBackup = { ...items[app.ruleIndex] };
				drawMatch();
			}, '组内匹配');
		if (members) {
			members.className = 'sv-rule-members';
			members.size = Math.min(rules.length, 5);
		}

		const choices = exits.concat(speedChoices(tests), app.status.nodes.map(name => ['node:' + name, '固定 · ' + name]));
		if (!choices.some(([value]) => value === first.exit)) choices.push([first.exit, exitLabel(first.exit) + '（已不存在）']);
		const target = select(choices, first.exit, ev => {
			const next = ev.target.value;
			if (named && groups.some((g, n) => Math.abs(n - active) === 1 && g.rules[0].source === first.source && g.rules[0].exit === next)) {
				target.value = first.exit;
				return app.note('相邻分流组同名且出口相同，请先修改组名，避免合并。', true);
			}
			rules.forEach((rule, n) => {
				setExit(rule, next, restricted);
				if (members) members.options[n].textContent = describe(rule, n);
			});
			changed(...rules);
			drawMatch();
		}, '规则出口');
		target.disabled = readonly || rules.every(restricted);

		const name = el('input', { type: 'text', class: 'sv-rule-name', value: first.source || '', 'aria-label': '组名', change: ev => {
			const text = ev.target.value.trim();
			if (!text || groups.some((g, n) => n !== active && g.rules[0].source === text)) {
				ev.target.value = first.source;
				return app.note('请填写不重复的分流组名称。', true);
			}
			ev.target.value = text;
			rules.forEach(r => { r.source = text; });
			changed(...rules);
		} });
		name.disabled = readonly || rules.every(restricted);

		const addMatch = btn('新增匹配', () => {
			const index = start + rules.length;
			const match = items[app.ruleIndex];
			items.splice(index, 0, { source: first.source, kind: 'DOMAIN-SUFFIX', value: '', exit: first.exit,
				...(match.network && { network: match.network }), ...(match.inbound && { inbound: match.inbound }),
				enabled: first.exit !== 'off' });
			app.ruleQuery = '';
			markDirty();
			edit(index, true);
		}, 'sv-blue sv-plain', 'plus');
		// Never add an unrestricted match to a group with extra conditions.
		addMatch.disabled = readonly || items.length >= 512 || rules.some(r => r.protocol || conditional(r, protocolRules));

		function drawMatch() {
			const i = app.ruleIndex;
			const rule = items[i];
			const invalid = app.ruleError && app.ruleError.index === i;
			const error = el('p', { class: 'sv-red', role: 'alert', tabindex: '-1' }, invalid && app.ruleError.message);
			function update(key, value) {
				rule[key] = value;
				if (members) members.options[i - start].textContent = describe(rule, i - start);
				changed(rule);
			}
			const kind = select(rule.kind === 'IP-CIDR6' ? [['IP-CIDR6', 'IPv6 · 仅保留']] : kinds,
				rule.kind, ev => update('kind', ev.target.value), '规则类型');
			const match = el('input', { type: 'text', value: rule.value, placeholder: '填写匹配值', 'aria-label': '匹配值',
				'aria-invalid': invalid ? 'true' : null, input: ev => update('value', ev.target.value) });
			function remove() {
				items.splice(i, 1);
				markDirty();
				edit(members ? Math.min(i, start + rules.length - 2) : null);
			}
			const cancel = btn(named ? '撤销匹配' : '取消', () => {
				if (!app.ruleBackup) return remove();
				if (named) {
					rule.kind = app.ruleBackup.kind;
					rule.value = app.ruleBackup.value;
					for (const key of ['network', 'inbound']) {
						if (app.ruleBackup[key] == null) delete rule[key];
						else rule[key] = app.ruleBackup[key];
					}
				} else Object.assign(rule, app.ruleBackup);
				if (invalid) app.ruleError = null;
				edit(null);
			});
			const retry = btn(invalid ? '重新校验' : '校验配置', () => app.preview(), 'sv-blue', 'refresh-cw');
			const del = btn(named ? '删除匹配' : '删除规则', remove, 'sv-red sv-plain', 'trash-2');
			const network = select([['', 'TCP 与 UDP'], ['tcp', '仅 TCP'], ['udp', '仅 UDP']],
				rule.network === 'tcp,udp' ? '' : rule.network || '', ev => {
					if (ev.target.value) update('network', ev.target.value);
					else { delete rule.network; changed(rule); }
				}, '传输协议');
			const inbound = select([['', '不限'], ['tproxy', '仅 TPROXY']], rule.inbound || '', ev => {
				if (ev.target.value) update('inbound', ev.target.value);
				else { delete rule.inbound; changed(rule); }
			}, '入站类型');
			match.disabled = kind.disabled = del.disabled = cancel.disabled = network.disabled = inbound.disabled = readonly || restricted(rule) || !!rule.protocol;
			retry.disabled = readonly || app.status.revision !== app.draftRevision;
			const detail = rule.kind === 'IP-CIDR6' ? '当前不接管 IPv6，仅保留原匹配值。' : '附加条件暂不支持，保留原值并停用。';
			fields.replaceChildren(box('sv-stack',
				members && box('sv-between', el('small', {}, '启用匹配项 #' + number(i - start)), toggleFor(rule, i, value => update('enabled', value))),
				restricted(rule) && notice('warn', detail, conditions(rule)),
				!restricted(rule) && rule.protocol && notice('neutral', '仅在识别到所列应用协议时匹配', conditions(rule)),
				field('规则类型', kind), box('sv-form', field('匹配值', match), error),
				!restricted(rule) && !rule.protocol && box('sv-form', field('传输协议', network), field('入站类型', inbound))));
			actions.replaceChildren(del, box('sv-actions', cancel, retry));
		}
		drawMatch();
		return box('sv-card sv-editor', box('sv-between sv-editor-head', title(named ? '编辑分流组' : '编辑规则', '#' + number(active)),
			btn('', () => edit(null), 'sv-plain', 'x', '返回列表')),
			box('sv-pad sv-stack', named && field('组名', name), named && field('整组出口', target), named && priority,
				named && box('sv-between', el('strong', {}, '匹配项 · ' + rules.length), addMatch),
				members, fields, !named && field('出站策略', target), !named && priority), actions);
	}

	const discard = btn('放弃更改', () => {
		app.resetDraft();
		app.note('');
		render(app);
	}, 'sv-plain sv-blue', 'undo-2');
	discard.disabled = readonly;
	fallback.append(box('sv-grow', el('strong', {}, '默认策略'), el('p', {}, '没有规则命中时使用')));
	for (const [value, text] of targets.concat(speedChoices(tests))) {
		const radio = el('input', { type: 'radio', name: 'sv-default', value, change: () => {
			app.draft.default = value;
			changed();
		} });
		radio.disabled = readonly;
		radio.checked = app.draft.default === value;
		fallback.append(el('label', { class: 'sv-flex' }, radio, text));
	}
	const current = app.status.activeRevision;
	const tailscale = el('input', { type: 'checkbox', change: ev => {
		if (ev.target.checked) app.draft.tailscale = true;
		else delete app.draft.tailscale;
		markDirty();
	} });
	tailscale.checked = !!app.draft.tailscale;
	tailscale.disabled = readonly;
	const privatePath = app.status.privateTunnel && box('sv-pad sv-stack',
		el('label', { class: 'sv-flex' }, tailscale, '允许接管范围访问 Tailscale 设备'),
		el('p', {}, '自动识别 Tailscale IPv4 设备，无需填写目标 IP。预览时核对范围；已识别目标失去隧道路由时不走普通出口。'));
	const left = box('sv-card', box('sv-between sv-pad sv-rule-head',
		box('', title('分流规则', grouped ? groups.length + ' 组' : items.length),
			el('p', {}, grouped ? '共 ' + items.length + ' 条匹配，命中第一条后停止。' : '从上到下匹配，命中第一条后停止。')),
		box('sv-flex', search, add)), list, privatePath, fallback,
		box('sv-between sv-actions sv-footer', box('sv-flex', icon('file-check-2', 17, 'sv-green'),
			current ? '当前配置 v' + current + ' · 已启用 ' + (app.status.settings.rules || []).filter(r => r.enabled).length + ' 条' : '尚未应用配置'),
			box('sv-actions', discard, save)));
	if (active >= 0) right.append(editor());
	right.append(summary);
	drawPriority();
	drawTable();
	drawPreview();
	const scroll = app.content.querySelector('.sv-rule-layout .sv-table')?.scrollTop;
	app.content.replaceChildren(box('sv-rule-layout', left, right));
	if (scroll) list.scrollTop = scroll;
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
	app.content.querySelector('.sv-rule-table .sv-selected')?.scrollIntoView({ block: 'nearest' });
	const input = app.content.querySelector('[aria-invalid=true]');
	(input.disabled ? app.content.querySelector('.sv-editor [role=alert]') : input).focus();
	return true;
}

return baseclass.extend({ render, showError, changeRows, exitName: label });
