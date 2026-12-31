'use strict';
'require baseclass';
'require sailvia.widgets as w';

const { el, box, btn, title, badge, notice, field, select } = w;
const copy = records => records.map(r => ({ ...r }));

function panel(app) {
	const card = box('sv-card sv-pad sv-stack', title('本地 DNS 管理'));
	if (app.status.captureAvailable === false || !app.canWrite) {
		card.append(el('p', {}, app.status.captureAvailable === false ? '此构建锁定本地 DNS 管理。' : '需要 Sailvia 写权限。'));
		return card;
	}
	const state = app.localDNSDraft || (app.localDNSDraft = {
		current: null, enabled: false, records: [], dirty: false, pending: false,
		message: '', bad: false, query: '', paste: '', probe: '', kind: 'A', transport: 'udp', export: false
	});
	const body = box('sv-stack');
	card.append(body);
	state.render = draw;

	function load(view) {
		state.current = view;
		state.records = copy(view.records || []);
		state.enabled = view.enabled;
		state.dirty = false;
	}

	async function act(method, args, use, success) {
		if (state.pending) return;
		state.pending = true;
		state.message = '正在处理…';
		state.bad = false;
		state.render();
		try {
			const data = await app.request(method, args);
			state.message = success || '';
			use(data);
		} catch (error) {
			state.message = error.message || '本地 DNS 请求失败。';
			state.bad = true;
		} finally {
			state.pending = false;
			state.render();
		}
	}

	function input(label, value, onInput, max) {
		const node = el('input', { type: 'text', 'aria-label': label, value, maxlength: max, autocomplete: 'off',
			input: ev => onInput(ev.target.value) });
		node.disabled = state.pending;
		return field(label, node);
	}

	function draw() {
		const current = state.current;
		const reload = btn(state.dirty ? '放弃草稿并重新读取' : current ? '刷新状态' : '读取记录',
			() => act('localDNSList', [], load));
		reload.disabled = state.pending;
		const feedback = el('p', { role: 'status', 'aria-live': 'polite', class: state.bad ? 'sv-red' : '' }, state.message);
		if (!current || !current.available) {
			body.replaceChildren(reload, feedback, ...(current?.problem ? [notice('error', current.problem)] : []));
			return;
		}
		const path = current.captured ?
			notice('neutral', '已接入所选 IPv4 客户端 · 实验性', '仅匹配启用的完整域名；停用时转交原解析器。不改变系统 DNS、DHCP 或代理。') :
			notice('neutral', '仅独立解析 · 未接入 LAN 接管', '仅已授权管理员可在此探测已提交记录。');
		const status = current.enabled ? current.problem ? badge('未通过检查', 'warn') :
			current.running ? badge('独立解析器运行中', 'ok') : badge('等待恢复', 'warn') : badge('已停用', 'neutral');
		const apply = (enabled, records) => act('localDNSApply', [{ revision: current.revision, enabled, records }], load,
			enabled ? '已保存独立解析器配置。' : '独立解析器已停用；记录仍保留。');
		const save = btn('保存本地 DNS', () => apply(state.enabled, copy(state.records)), 'sv-primary');
		save.disabled = state.pending || !state.dirty;
		const stop = btn('停用解析器 · 保留已保存记录', () => apply(false, copy(current.records || [])), 'sv-red');
		stop.disabled = state.pending || !current.enabled;
		const retry = btn('重试解析器', () => act('localDNSReplay', [], view => {
			if (!state.dirty) load(view);
			else if (view.revision === current.revision) state.current = view;
			else {
				state.message = '已保存的记录已变更；请重新读取后再修改。';
				state.bad = true;
			}
		}, '已重新检查解析器。'));
		retry.disabled = state.pending || !current.enabled;
		const toggle = el('input', { type: 'checkbox', change: ev => {
			state.enabled = ev.target.checked;
			markDirty();
		} });
		toggle.disabled = state.pending;
		toggle.checked = state.enabled;
		function markDirty() { state.dirty = true; reload.textContent = '放弃草稿并重新读取'; save.disabled = state.pending; }
		const add = btn('添加精确域名', () => {
			state.query = '';
			state.records.push({ name: '', ipv4: '', enabled: true, note: '' });
			markDirty();
			draw();
		});
		add.disabled = state.pending || state.records.length >= 128;
		const rows = box('sv-stack');
		function drawRows() {
			const filter = state.query.trim().toLowerCase();
			rows.replaceChildren(...state.records.flatMap((record, i) => {
				if (filter && ![record.name, record.ipv4, record.note].some(text => (text || '').toLowerCase().includes(filter))) return [];
				const enabled = el('input', { type: 'checkbox', change: ev => { record.enabled = ev.target.checked; markDirty(); } });
				enabled.checked = record.enabled;
				enabled.disabled = state.pending;
				const remove = btn('删除', () => { state.records.splice(i, 1); markDirty(); draw(); });
				remove.disabled = state.pending;
				return [box('sv-card sv-pad sv-stack', box('sv-form',
					input('完整域名', record.name, val => { record.name = val.trim(); markDirty(); }, 254),
					input('IPv4', record.ipv4, val => { record.ipv4 = val.trim(); markDirty(); }, 15),
					input('备注', record.note || '', val => { record.note = val; markDirty(); }, 256)),
					box('sv-between', el('label', { class: 'sv-flex' }, enabled, '启用该记录'), remove))];
			}));
			if (!rows.childElementCount) rows.append(el('p', {}, filter ? '没有匹配的记录。' : '没有本地 DNS 记录。'));
		}
		const search = el('input', { type: 'search', 'aria-label': '搜索记录', placeholder: '搜索记录', value: state.query,
			input: ev => { state.query = ev.target.value; drawRows(); } });
		search.disabled = state.pending;
		drawRows();
		const probe = btn('查询已保存记录', () => act('localDNSProbe', [{ name: state.probe, kind: state.kind, transport: state.transport }],
			answer => { state.message = answer.ipv4 ? 'A · ' + answer.ipv4 : answer.code === 'REFUSED' ? '没有启用的精确匹配。' : answer.code; }));
		probe.disabled = state.pending;
		const kind = select(['A', 'AAAA', 'HTTPS', 'SVCB'].map(s => [s, s]), state.kind, ev => { state.kind = ev.target.value; }, '查询类型');
		const transport = select([['udp', 'UDP'], ['tcp', 'TCP']], state.transport, ev => { state.transport = ev.target.value; }, '传输');
		kind.disabled = transport.disabled = state.pending;
		const paste = el('textarea', { rows: 3, maxlength: 65536, 'aria-label': '导入记录',
			placeholder: '每行 域名=IPv4，或粘贴已导出的 JSON', input: ev => { state.paste = ev.target.value; } });
		paste.value = state.paste;
		paste.disabled = state.pending;
		const importPreview = btn('预检并加入草稿', () => {
			if (state.dirty) { state.message = '请先保存或放弃现有草稿，再导入。'; state.bad = true; draw(); return; }
			return act('localDNSImportPreview', [{ revision: current.revision, text: state.paste }], records => {
				state.records = copy(records);
				state.dirty = true;
				state.paste = '';
			}, '已加入草稿，尚未保存。');
		});
		importPreview.disabled = state.pending;
		const exportButton = btn(state.export ? '关闭导出' : '查看已保存记录 JSON', () => { state.export = !state.export; draw(); });
		const details = el('details', { open: state.paste || state.export ? '' : null }, el('summary', {}, '粘贴迁移与导出'),
			el('p', {}, '不会读取或改写系统配置。文本导入的记录默认为停用；JSON 保留备注和记录状态。'), paste,
			box('sv-actions', importPreview, exportButton));
		if (state.export) {
			const output = el('textarea', { readonly: 'readonly', rows: 4, 'aria-label': '导出的本地记录 JSON' });
			output.value = JSON.stringify(current.records || [], null, 2);
			details.append(output);
		}
		body.replaceChildren(path, box('sv-between', status, el('small', {}, '本地修订 v' + current.revision)),
			...(current.problem ? [notice('warn', current.problem)] : []), feedback,
			el('label', { class: 'sv-flex' }, toggle, '启用独立解析器（提交后生效）'),
			box('sv-actions', save, reload, retry, stop), box('sv-between', search, add), rows,
			box('sv-stack', title('记录诊断'), input('查询完整域名', state.probe, val => { state.probe = val.trim(); }, 254),
				box('sv-actions', kind, transport, probe)), details);
	}

	draw();
	return card;
}

return baseclass.extend({ panel });
