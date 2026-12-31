'use strict';
'require view';
'require rpc';
'require poll';
'require ui';
'require sailvia.widgets as w';
'require sailvia.overview as overview';
'require sailvia.subscriptions as subscriptions';
'require sailvia.rules as rules';
'require sailvia.connections as connections';
'require sailvia.settings as settings';

const { el, box, icon, btn, empty } = w;
const views = { overview, subscriptions, rules, connections, settings };
const hostHints = rpc.declare({ object: 'luci-rpc', method: 'getHostHints', expect: { '': {} } });

var tabs = {
	overview: '概览', subscriptions: '订阅与节点', rules: '分流规则',
	connections: '实时连接', settings: '设置与诊断'
};
const refreshSeconds = 2;
const maxConnectionAge = 10000;
var methods = {
	status: [], diagnostics: [], connections: [],
	inspect: ['revision', 'url', 'feedId', 'name', 'schedule'], import: ['revision', 'token'],
	refresh: ['revision', 'feedId'], editFeed: ['revision', 'feedId', 'name', 'schedule'], removeFeed: ['revision', 'feedId'],
	saveDraft: ['revision', 'settings'], preview: ['revision', 'settings'], apply: ['revision', 'settings'],
	disable: ['revision'], rollback: ['revision'], select: ['revision', 'node'],
	localDNSList: [], localDNSApply: ['change'], localDNSProbe: ['check'],
	localDNSImportPreview: ['migration'], localDNSReplay: []
};
var calls = {};
Object.keys(methods).forEach(function(name) {
	calls[name] = rpc.declare({ object: 'sailvia', method: name, params: methods[name],
		expect: { '': {} }, reject: true });
});

function request(method, args) {
	return calls[method].apply(null, args || []).then(function(response) {
		if (!response.ok)
			throw new Error(response.error || 'Sailvia 没有返回结果');
		return response.data;
	});
}

return view.extend({
	handleSave: null,
	handleSaveApply: null,
	handleReset: null,
	request,

	async load() {
		try {
			const status = await request('status');
			// Host hints are optional. Never turn an IP guess into a device identity.
			const hosts = Object.create(null);
			const hints = await hostHints().catch(() => ({}));
			for (const hint of Object.values(hints)) {
				for (const ip of hint.ipaddrs || []) hosts[ip] = hint.name || '';
			}
			return { status, hosts };
		} catch (err) {
			return { error: err.message };
		}
	},

	render(data) {
		this.main = box('sv-workspace');
		const page = box('sailvia sv-app', el('link', { rel: 'stylesheet', href: L.resource('sailvia/style.css') + '?v=6' }), this.main);
		w.theme(page);
		window.matchMedia('(prefers-color-scheme: dark)').addEventListener('change', () => w.theme(page));
		new MutationObserver(() => w.theme(page)).observe(document.body, { attributes: true, attributeFilter: ['theme'] });
		if (data.error) {
			this.main.append(empty('cloud-off', '暂时无法读取 Sailvia', data.error, btn('重新加载', () => location.reload())));
			return page;
		}
		this.status = data.status;
		this.hosts = data.hosts;
		this.feed = { state: 'loading', rows: [], lastSuccess: null };
		this.filters = { source: '', target: '', exit: '' };
		this.selected = '';
		this.banner = el('div', { class: 'sv-feedback', role: 'status', 'aria-live': 'polite' });
		this.canWrite = L.hasViewPermission();
		this.events = [];
		this.resetDraft();
		this.draw();
		window.addEventListener('hashchange', () => {
			this.selected = '';
			this.paused = false;
			this.diagnosticLoaded = false;
			if (!this.busy) this.note(this.navigationNotice || '', !!this.navigationNotice);
			this.navigationNotice = '';
			this.draw();
			this.update();
		});
		poll.add(() => this.update(), refreshSeconds);
		return page;
	},

	tab() {
		const name = window.location.hash.slice(1);
		return Object.hasOwnProperty.call(tabs, name) ? name : 'overview';
	},

	resetDraft() {
		this.draft = JSON.parse(JSON.stringify(this.status.draft || this.status.settings));
		this.draft.rules = this.draft.rules || [];
		this.draft.selected = this.status.preferredNode || this.draft.selected;
		this.draftRevision = this.status.revision;
		this.dirty = false;
		this.ruleIndex = null;
		this.ruleError = null;
		this.ruleBackup = null;
		this.nodeChoice = '';
	},

	note(text, bad) {
		this.banner.textContent = text || '';
		this.banner.classList.toggle('sv-error', !!bad);
	},

	log(message, failed = false) {
		// Session-only, constant labels. Never log RPC arguments or destinations.
		this.events.unshift({ at: Date.now(), message, failed });
		this.events.length = Math.min(this.events.length, 24);
	},

	async perform(action, args, success, preserveDraft = false) {
		if (this.busy || !this.canWrite) return;
		if (['apply', 'disable', 'rollback'].includes(action) && this.status.captureAvailable === false)
			return this.note('界面预览 · 接管锁定', true);
		const tab = this.tab();
		if (this.dirty && this.draftRevision !== this.status.revision && preserveDraft)
			return this.note('配置已在其他页面更新，请先撤销本页草稿并重新核对。', true);
		this.busy = true;
		this.note('正在处理…');
		this.main.setAttribute('aria-busy', 'true');
		try {
			const data = await request(action, args);
			this.statusError = '';
			if (action === 'preview') {
				if (JSON.stringify(this.draft) !== JSON.stringify(args[1]))
					return this.note('校验期间配置已变更，请重新校验。', true);
				this.note('');
				this.ruleError = null;
				this.log('待应用配置校验通过');
				if (tab === this.tab()) {
					if (tab === 'rules') rules.render(this);
					settings.confirm(this, data);
				}
				return;
			}
			this.status = data;
			this.diagnosticLoaded = false;
			if (['refresh', 'import', 'editFeed', 'removeFeed'].includes(action)) {
				this.subscriptionError = '';
				this.nodeChoice = '';
				this.nodeQuery = '';
			}
			if (action === 'select') {
				this.draft.selected = data.preferredNode || data.settings.selected;
				this.nodeChoice = '';
			}
			if (!preserveDraft || !this.dirty) this.resetDraft();
			else this.draftRevision = data.revision;
			if (['disable', 'apply', 'rollback'].includes(action)) {
				this.feed = { state: data.running ? 'loading' : 'stopped', rows: [], lastSuccess: null };
				this.paused = false;
			}
			if (action === 'apply') {
				ui.hideModal();
				this.log('配置 v' + data.activeRevision + ' 已应用');
				settings.result(this, data);
			} else this.log(success);
			this.note(action === 'apply' ? '' : success);
			this.draw();
		} catch (error) {
			const message = error.message || '后台请求失败';
			this.log(({ saveDraft: '保存规则', editFeed: '编辑订阅', removeFeed: '删除订阅', import: '订阅导入', select: '选择出口', refresh: '订阅刷新', preview: '配置校验',
				apply: '配置应用', rollback: '恢复配置', disable: '停用接管' })[action] + '失败', true);
			if (action === 'refresh') {
				this.subscriptionError = message;
				this.lastRefreshId = args[1];
				if (this.tab() === 'subscriptions') {
					this.note('');
					subscriptions.render(this);
					return;
				}
			}
			if (action === 'apply') {
				ui.hideModal();
				try { this.status = await request('diagnostics'); this.diagnosticLoaded = true; }
				catch (_) { this.statusError = '无法核实当前接管状态'; }
				this.draw();
				settings.result(this, this.status, message);
			}
			if (['preview', 'saveDraft'].includes(action) && this.tab() === 'rules' && rules.showError(this, message)) {
				this.note('');
				return;
			}
			this.note(message, true);
		} finally {
			this.busy = false;
			this.main.removeAttribute('aria-busy');
		}
	},

	preview() {
		if (this.draftRevision !== this.status.revision)
			return this.note('配置已更新，请撤销旧草稿后再校验。', true);
		if (!this.draft.device) {
			const message = '请在设置与诊断中填写测试设备 IPv4 地址。';
			if (this.tab() === 'settings') this.note(message, true);
			else {
				this.navigationNotice = message;
				window.location.hash = 'settings';
			}
			return;
		}
		return this.perform('preview', [this.draftRevision, JSON.parse(JSON.stringify(this.draft))]);
	},

	updateHealth() {
		const state = this.status, locked = state.captureAvailable === false;
		const warning = this.statusError || (!state.running && state.enabled);
		const label = this.statusError ? '状态未知' : locked ? '界面预览 · 接管锁定' :
			state.running ? '服务运行中' : state.enabled ? '核心不可用' : '服务已停用';
		const toggle = btn('', () => {
			if (state.enabled) settings.disable(this);
			else if (this.draft.device) this.preview();
			else window.location.hash = 'settings';
		}, 'sv-toggle', null, state.enabled ? '停用接管' : '启用服务');
		toggle.setAttribute('role', 'switch');
		toggle.setAttribute('aria-checked', String(!!state.enabled));
		toggle.disabled = locked || !!this.statusError || !this.canWrite;
		toggle.title = locked ? '此版本仅供界面预览，不会接管流量' : label;
		this.health.replaceChildren(el('i', { class: 'sv-dot', 'data-state': warning ? 'warning' : state.running ? 'running' : 'idle' }),
			el('span', {}, label), toggle);
	},

	expireFeed() {
		if (this.feed.state !== 'fresh' || Date.now() - this.feed.lastSuccess < maxConnectionAge) return;
		this.feed.state = 'stale';
		this.feed.rows = [];
		if (this.tab() === 'connections') connections.update(this);
		if (this.tab() === 'overview') overview.render(this);
	},

	async update() {
		this.expireFeed();
		const tab = this.tab();
		if (this.busy || this.loading) return;
		this.loading = true;
		const showFeed = (tab === 'connections' || tab === 'overview') && !this.paused;
		const before = this.status;
		const previousError = this.statusError;
		const previousFeed = this.feed.state;
		try {
			const [state, feed] = await Promise.allSettled([
				request(tab === 'settings' ? 'diagnostics' : 'status'),
				showFeed ? request('connections') : null
			]);
			if (tab !== this.tab() || this.busy || this.status !== before) return;
			this.statusError = state.status === 'fulfilled' ? '' : state.reason?.message || '无法读取服务状态';
			if (tab === 'settings') this.diagnosticLoaded = !this.statusError;
			let redraw = false;
			if (!this.statusError) {
				this.status = state.value;
				if (this.draftRevision !== this.status.revision) {
					// Controls and their handlers close over the original draft.
					// A replacement must also replace those controls.
					if (!this.dirty) { this.resetDraft(); redraw = true; }
					else this.note('配置已在其他页面更新。请核对改动并撤销旧草稿后再应用。', true);
				}
			}
			if (showFeed && !this.paused) {
				window.clearTimeout(this.feedExpiry);
				if (feed.status === 'fulfilled' && feed.value && feed.value.available && Array.isArray(feed.value.connections)) {
					this.feed = { state: 'fresh', rows: feed.value.connections, lastSuccess: Date.now() };
					this.feedExpiry = window.setTimeout(() => this.expireFeed(), maxConnectionAge);
				} else {
					const stopped = feed.status === 'fulfilled' && !this.statusError && !this.status.running && !this.status.enabled;
					this.feed.state = stopped ? 'stopped' : 'unavailable';
					this.feed.rows = [];
				}
			}
			if (redraw) return this.draw();
			if (tab === 'overview' && (this.status.activeRevision || previousError !== this.statusError || previousFeed !== this.feed.state ||
				JSON.stringify(before) !== JSON.stringify(this.status))) overview.render(this);
			if (tab === 'connections' && !this.paused) connections.update(this);
			if (tab === 'settings') settings.update(this);
			if (previousError !== this.statusError || before.enabled !== this.status.enabled ||
				before.running !== this.status.running || before.captureAvailable !== this.status.captureAvailable) this.updateHealth();
		} finally {
			this.loading = false;
			if (tab !== this.tab()) this.update();
		}
	},

	draw() {
		const current = this.tab();
		const nav = el('nav', { class: 'sv-nav', 'aria-label': 'Sailvia' }, Object.keys(tabs).map(name =>
			el('a', { href: '#' + name, 'aria-current': name === current ? 'page' : null }, tabs[name])));
		const compact = w.select(Object.entries(tabs), current, ev => { window.location.hash = ev.target.value; }, 'Sailvia 页签');
		compact.className = 'sv-compact-nav';
		this.health = el('span', { class: 'sv-health', role: 'status' });
		this.updateHealth();
		this.content = box('sv-content');
		this.main.replaceChildren(box('sv-top',
			el('strong', { class: 'sv-brand', 'aria-label': 'Sailvia' }, icon('brand', 32)), nav, compact, this.health),
			this.banner, this.content);
		views[current].render(this);
	},

	clearFilters() {
		this.filters = { source: '', target: '', exit: '' };
		this.selected = '';
		connections.render(this);
		this.targetFilter.focus();
	},

	feedTime() {
		return this.feed.lastSuccess ? '上次更新于 ' + w.clock(this.feed.lastSuccess) : '尚未收到连接数据';
	},

	feedEmpty(filtered) {
		const retry = () => {
			this.paused = false;
			if (this.tab() === 'connections') connections.render(this);
			this.update();
		};
		switch (this.feed.state) {
		case 'stale': return empty('clock', '连接数据已过期', this.feedTime() + '，暂不显示旧记录。', btn('刷新', retry, 'sv-plain sv-blue'));
		case 'unavailable': return empty('cloud-off', '核心暂不可用', '无法读取 Mihomo 的实时连接。', btn('重试', retry, 'sv-plain sv-blue'));
		case 'loading': return empty('activity', '正在读取连接');
		case 'stopped': return empty('power', '暂无接管流量', '只显示经过 Sailvia 的连接。');
		}
		if (filtered) return empty('search-x', '没有符合筛选条件的连接', '', btn('清除筛选', () => this.clearFilters(), 'sv-plain sv-blue'));
		return empty('activity', '暂无活动连接', '未经过 Sailvia 的流量不会显示，不能据此判断为直连。');
	}
});
