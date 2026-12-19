'use strict';
'require view';
'require rpc';
'require poll';
'require ui';

var tabs = {
	overview: '概览', subscriptions: '订阅与节点', rules: '分流规则',
	connections: '实时连接', settings: '设置与诊断'
};
var refreshSeconds = 2;
var maxConnectionAge = 10000;
var methods = {
	status: [], diagnostics: [], connections: [], inspect: ['revision', 'url'], import: ['revision', 'token'],
	refresh: ['revision'], preview: ['revision', 'settings'], apply: ['revision', 'settings'],
	disable: ['revision'], rollback: ['revision'], select: ['revision', 'node']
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

function button(text, callback, primary) {
	return E('button', { class: 'sv-button' + (primary ? ' sv-primary' : ''), type: 'button', click: callback }, text);
}

function select(options, selected, change, label) {
	var el = E('select', { 'aria-label': label, change: change }, options.map(function(item) {
		return E('option', { value: item[0] }, item[1]);
	}));
	el.value = selected;
	return el;
}

function field(label, control) {
	return E('label', { class: 'sv-field' }, [ E('span', {}, label), control ]);
}

function card(title, children, extra) {
	return E('section', { class: 'sv-card' + (extra ? ' ' + extra : '') }, [ E('h3', {}, title) ].concat(children));
}

function timestamp(value) {
	var date = value && new Date(value);
	return date && !isNaN(date.getTime()) ? date.toLocaleString() : '未知';
}

function elapsed(value) {
	var started = Date.parse(value);
	if (!Number.isFinite(started)) return '未知';
	var seconds = Math.max(0, Math.floor((Date.now() - started) / 1000));
	return [Math.floor(seconds / 3600), Math.floor(seconds / 60) % 60, seconds % 60]
		.map(function(part) { return String(part).padStart(2, '0'); }).join(':');
}

function size(value) {
	if (!Number.isFinite(value) || value < 0) return '未知';
	var unit = 0;
	while (value >= 1024 && unit < 3) { value /= 1024; unit++; }
	return (unit ? value.toFixed(1) : value) + ' ' + ['B', 'KiB', 'MiB', 'GiB'][unit];
}

function endpoint(host, port) {
	if (!host) return '未知';
	if (!port || port === '0') return host;
	return (host.indexOf(':') >= 0 ? '[' + host + ']' : host) + ':' + port;
}

function ruleName(row) {
	if (!row.ruleType) return '未知';
	if (row.ruleType.toLowerCase() === 'match') return '默认策略';
	return row.ruleType + (row.ruleValue ? ' · ' + row.ruleValue : '');
}

function exitName(row) {
	if (row.exitKind === 'direct') return '直连';
	return row.exitKind === 'proxy' && row.exit ? row.exit : '未知';
}

function groupName(row) {
	return row.policyGroup || (row.exitKind === 'direct' ? '不适用' : '未知');
}

function path(row) {
	return E('ol', { class: 'sv-path', 'aria-label': '连接路径' }, [
		['来源设备', endpoint(row.sourceIp, row.sourcePort), 'device'],
		['命中规则', ruleName(row), 'rule'],
		['策略组', groupName(row), 'group'],
		['实际出口', exitName(row), 'exit']
	].map(function(part) {
		return E('li', {}, [
			E('span', { class: 'sv-path-mark sv-path-' + part[2], 'aria-hidden': 'true' }),
			E('div', {}, [E('span', { class: 'sv-muted' }, part[0]), E('strong', {}, part[1])])
		]);
	}));
}

function tag(text, tone) {
	return E('span', { class: 'sv-tag' + (tone ? ' sv-tag-' + tone : '') }, text);
}

function facts(items) {
	return E('dl', { class: 'sv-facts' }, items.map(function(item) {
		return E('div', {}, [E('dt', {}, item[0]), E('dd', {}, item[1])]);
	}));
}

function emptyState(tone, title, detail, action) {
	return E('div', { class: 'sv-empty sv-empty-' + tone, role: 'status' }, [
		E('span', { class: 'sv-state-mark', 'aria-hidden': 'true' }),
		E('div', {}, [E('strong', {}, title), detail ? E('p', {}, detail) : '']),
		action || ''
	]);
}

var ruleTypes = [
	['SRC-IP-CIDR', '来源 IPv4 / CIDR'], ['DOMAIN', '完整域名'], ['DOMAIN-SUFFIX', '域名后缀'],
	['IP-CIDR', '目标 IPv4 / CIDR'], ['GEOSITE', 'GeoSite'], ['GEOIP', 'GeoIP']
];
var exits = [['direct', '直连'], ['proxy', '默认代理']];

return view.extend({
	handleSave: null,
	handleSaveApply: null,
	handleReset: null,

	load: function() {
		return request('status').then(function(data) { return { status: data }; },
			function(error) { return { error: error.message }; });
	},

	render: function(data) {
		var self = this;
		self.status = data.status;
		self.feed = { state: 'loading', rows: [], lastSuccess: null };
		self.selected = '';
		self.filters = { source: '', target: '', exit: '' };
		self.main = E('div');
		self.banner = E('div', { class: 'sv-feedback', role: 'status', 'aria-live': 'polite' });
		self.page = E('div', { class: 'sailvia sv-app' }, [E('link', { rel: 'stylesheet', href: L.resource('sailvia/style.css') }), self.main]);
		if (data.error) {
			self.main.append(card('Sailvia', [E('p', {}, data.error), button('重新加载', function() { window.location.reload(); })]));
			return self.page;
		}
		self.canWrite = L.hasViewPermission();
		self.resetDraft();
		self.draw();
		window.addEventListener('hashchange', function() {
			self.selected = '';
			if (!self.busy) self.note(self.navigationNotice || '', !!self.navigationNotice);
			self.navigationNotice = '';
			self.draw();
			self.update();
		});
		poll.add(function() { return self.update(); }, refreshSeconds);
		return self.page;
	},

	tab: function() {
		var name = window.location.hash.slice(1);
		return Object.hasOwnProperty.call(tabs, name) ? name : 'overview';
	},

	link: function(name, text) {
		return E('a', { href: '#' + name }, text || tabs[name]);
	},

	resetDraft: function() {
		this.draft = JSON.parse(JSON.stringify(this.status.settings));
		this.draft.rules = this.draft.rules || [];
		this.draft.selected = this.status.preferredNode || this.draft.selected;
		this.draftRevision = this.status.revision;
		this.dirty = false;
	},

	note: function(text, bad) {
		this.banner.textContent = text;
		this.banner.classList.toggle('sv-error', !!bad);
	},

	perform: function(action, args, success, preserveDraft) {
		var self = this;
		if (self.busy || !self.canWrite) return Promise.resolve();
		var operationTab = self.tab();
		self.busy = true;
		self.note('正在处理…');
		return request(action, args).then(function(data) {
			if (action === 'preview') {
				self.note('');
				self.confirmApply(data);
				return;
			}
			self.status = data;
			if (action === 'refresh' || action === 'import') self.subscriptionError = '';
			if (!preserveDraft || !self.dirty) self.resetDraft();
			else self.draftRevision = data.revision;
			self.note(success || '');
			self.draw();
		}, function(error) {
			if (action === 'refresh') {
				self.subscriptionError = error.message;
				if (self.tab() === 'subscriptions') {
					self.note('');
					self.renderSubscriptions();
					return;
				}
			}
			if (action === 'apply' && self.tab() === operationTab && operationTab === 'settings') {
				request('diagnostics').then(function(data) {
					if (self.tab() !== 'settings') return;
					self.status = data;
					self.draw();
				}, function() {});
			}
			self.note(error.message, true);
		}).finally(function() { self.busy = false; });
	},

	updateHealth: function() {
		var state = this.status;
		var label = state.captureAvailable === false ? '界面预览 · 接管锁定' :
			state.running ? '服务运行中' : state.enabled ? '核心不可用' : '服务已停用';
		this.health.replaceChildren(
			E('span', { class: 'sv-health-dot', 'data-state': state.running ? 'running' : state.enabled ? 'warning' : 'idle', 'aria-hidden': 'true' }),
			label
		);
	},

	expireFeed: function(tab) {
		if (this.feed.state !== 'fresh' || Date.now() - this.feed.lastSuccess < maxConnectionAge) return;
		this.feed.state = 'stale';
		this.feed.rows = [];
		if (tab === 'connections') this.renderConnectionList();
		else if (tab === 'overview') this.renderOverview();
	},

	update: function() {
		var self = this;
		var tab = self.tab();
		self.expireFeed(tab);
		if (self.busy || self.loading || (tab === 'connections' && self.paused)) return Promise.resolve();
		self.loading = true;
		var showFeed = (tab === 'connections' || tab === 'overview') && !self.paused;
		return Promise.allSettled([
			request(tab === 'settings' ? 'diagnostics' : 'status'),
			showFeed ? request('connections') : Promise.resolve(null)
		]).then(function(results) {
			if (tab !== self.tab() || self.busy) return;
			var statusResult = results[0];
			if (statusResult.status === 'fulfilled') {
				self.status = statusResult.value;
				if (!self.dirty && self.draftRevision !== self.status.revision) self.resetDraft();
			}
			if (showFeed && !self.paused) {
				var connections = results[1];
				window.clearTimeout(self.feedExpiry);
				if (connections.status === 'fulfilled' && connections.value && connections.value.available &&
					Array.isArray(connections.value.connections)) {
					self.feed = { state: 'fresh', rows: connections.value.connections, lastSuccess: Date.now() };
					self.feedExpiry = window.setTimeout(function() { self.expireFeed(self.tab()); }, maxConnectionAge);
				} else {
					var stopped = connections.status === 'fulfilled' && statusResult.status === 'fulfilled' &&
						!self.status.running && !self.status.enabled;
					self.feed.state = stopped ? 'stopped' : 'unavailable';
					self.feed.rows = [];
				}
			}
			if (tab === 'overview') self.renderOverview();
			else if (tab === 'connections' && !self.paused) self.renderConnectionList();
			else if (tab === 'settings') {
				self.diagnosticLoaded = statusResult.status === 'fulfilled';
				self.diagnosticError = self.diagnosticLoaded ? '' : statusResult.reason.message;
				self.renderDiagnostic();
			}
			self.updateHealth();
		}).finally(function() {
			self.loading = false;
			if (tab !== self.tab()) self.update();
		});
	},

	draw: function() {
		var self = this;
		var current = self.tab();
		var nav = E('nav', { class: 'sv-nav', 'aria-label': 'Sailvia' },
			Object.keys(tabs).map(function(name) {
				var anchor = self.link(name);
				if (name === current) anchor.setAttribute('aria-current', 'page');
				return anchor;
			}));
		var compactNav = select(Object.entries(tabs), current, function(ev) {
			window.location.hash = ev.target.value;
		}, 'Sailvia 页签');
		compactNav.className = 'sv-compact-nav';
		self.health = E('span', { class: 'sv-health', role: 'status' });
		self.updateHealth();
		self.content = E('div', { class: 'sv-content' });
		self.main.replaceChildren(E('div', { class: 'sv-top' }, [
			E('strong', { class: 'sv-brand' }, [ E('img', { src: L.resource('sailvia/logo.svg'), alt: '' }), 'Sailvia' ]),
			nav, compactNav, self.health
		]), self.banner, self.content);
		switch (current) {
			case 'overview': self.renderOverview(); break;
			case 'subscriptions': self.renderSubscriptions(); break;
			case 'rules': self.renderRules(); break;
			case 'connections': self.renderConnections(); break;
			case 'settings': self.renderSettings(); break;
		}
	},

	feedEmpty: function(filtered) {
		var self = this;
		var state = self.feed.state;
		var retry = function() {
			self.paused = false;
			if (self.tab() === 'connections') self.renderConnections();
			self.update();
		};
		if (state === 'stale') return emptyState('warning', '连接数据已过期', '等待下一次成功刷新。', button('刷新', retry));
		if (state === 'unavailable') return emptyState('warning', '核心暂不可用', '无法读取 Mihomo 的实时连接。', button('重试', retry));
		if (state === 'loading') return emptyState('neutral', '正在读取连接');
		if (state === 'stopped') return emptyState('neutral', '暂无接管流量', '实时连接仅显示 Mihomo 已观察到的流量。');
		if (filtered) return emptyState('neutral', '没有符合筛选条件的连接', '', self.tab() === 'connections' ?
			button('清除筛选', function() { self.clearFilters(); }) : null);
		return emptyState('neutral', '暂无活动连接', '暂未观察到经过 Sailvia 的活动连接。');
	},

	feedTime: function() {
		return this.feed.lastSuccess ? '上次更新于 ' + new Date(this.feed.lastSuccess).toLocaleTimeString() : '尚未收到连接数据';
	},

	renderOverview: function() {
		var current = this.status;
		var active = document.activeElement;
		var focusedLink = this.content.contains(active) && active.tagName === 'A' ? active : null;
		function restoreFocus(content) {
			if (!focusedLink) return;
			var link = Array.from(content.querySelectorAll('a')).find(function(anchor) {
				return anchor.hash === focusedLink.hash && anchor.textContent === focusedLink.textContent;
			});
			if (link) link.focus({ preventScroll: true });
		}
		var latest = this.feed.state === 'fresh' && this.feed.rows[0];
		var first = !current.activeRevision;
		var locked = current.captureAvailable === false;
		var latestView = latest ? E('div', {}, [
			E('div', { class: 'sv-between sv-preview-target' }, [
				E('div', { class: 'sv-inline' }, [E('strong', {}, endpoint(latest.targetHost || latest.targetIp, latest.targetPort)),
					tag(latest.protocol || '未知')]),
				E('span', { class: 'sv-muted' }, '↓ ' + size(latest.download) + '　↑ ' + size(latest.upload))
			]),
			path(latest)
		]) : this.feedEmpty(false);
		var live = E('section', { class: 'sv-card' }, [
			E('div', { class: 'sv-section-head' }, [E('h3', {}, '实时连接'), this.link('connections', '查看全部连接 →')]),
			latestView,
			E('p', { class: 'sv-muted sv-footnote' }, this.feedTime())
		]);
		var metrics = E('section', { class: 'sv-card sv-metrics', 'aria-label': '运行状态' }, [
			facts([
				['运行时长', current.running ? elapsed(current.started) : '未运行'],
				['接管设备', current.running ? '1 台' : '0 台'],
				['当前配置', current.activeRevision ? 'v' + current.activeRevision : '待应用'],
				['代理核心', current.version ? 'Mihomo ' + current.version : 'Mihomo']
			])
		]);
		if (first) {
			var steps = [
				['准备节点', '导入一份 Clash 兼容订阅。', 'subscriptions', current.imported ? '查看订阅' : '导入订阅', current.imported],
				['选择出口', '为默认代理组保留一个出口。', 'subscriptions', '选择出口', !!(current.preferredNode || current.settings.selected)],
				['设定规则', '从上到下匹配，首条命中规则生效。', 'rules', '编辑规则', false],
				[locked ? '预览配置' : '选择测试设备', locked ? '查看设备范围与配置差异。' : '只对一台设备预览并确认接管。', 'settings', '打开设置', false]
			];
			var next = steps.findIndex(function(step) { return !step[4]; });
			this.content.replaceChildren(metrics, E('div', { class: 'sv-two-pane' }, [
				card(locked ? '先查看首版工作流程' : '先用一台设备验证分流', [
					E('ol', { class: 'sv-steps' }, steps.map(function(step, index) {
						return E('li', { class: next === index ? 'sv-step-active' : '' }, [
							tag(step[4] ? '✓' : String(index + 1), step[4] ? 'ok' : 'info'),
							E('div', {}, [E('strong', {}, step[0]), E('small', {}, step[1])]),
							E('a', { href: '#' + step[2] }, step[3] + ' →')
						]);
					}))
				]),
				E('div', { class: 'sv-stack' }, [live, card(locked ? '界面预览' : '启用前须知', [
					E('p', { class: 'sv-muted' }, locked ? '此构建可以查看界面和校验配置，接管已锁定。' :
						'试用只接管一台设备，其他设备及 LuCI 管理访问沿用原通道。')
				])])
			]));
			restoreFocus(this.content);
			return;
		}
		this.content.replaceChildren(metrics, live, E('div', { class: 'sv-columns' }, [
			card('快捷入口', [E('ul', { class: 'sv-links' }, [
				E('li', {}, this.link('subscriptions', '订阅与节点 · 选择出口 →')),
				E('li', {}, this.link('rules', '分流规则 · 编辑规则 →')),
				E('li', {}, this.link('settings', '接管范围 · 查看配置 →'))
			])]),
			card('最近错误', [current.lastError ? E('div', { class: 'sv-notice sv-notice-warning' }, [
				E('strong', {}, current.lastError.stage), E('p', {}, current.lastError.message),
				E('small', { class: 'sv-muted' }, timestamp(current.lastError.at))
			]) : E('p', { class: 'sv-muted' }, '暂无记录'), this.link('settings', '查看诊断 →')])
		]));
		restoreFocus(this.content);
	},

	renderSubscriptions: function() {
		var self = this;
		var current = self.status;
		var open = button(current.imported ? '重新导入' : '导入订阅', function() { self.subscriptionDialog(); }, true);
		var refresh = button('手动刷新', function() {
			self.perform('refresh', [current.revision], '节点列表已刷新，可预览并应用。', true);
		});
		open.disabled = !self.canWrite;
		refresh.disabled = !self.canWrite || !current.imported;
		var commit = button(current.running ? '切换节点' : '保存选择', function() {
			if (!self.draft.selected) return self.note('请先选择有效节点', true);
			self.perform('select', [current.revision, self.draft.selected], current.running ?
				'节点已切换。已有连接保留原出口。' : '出口已保存。首次启用时会一起应用。', true);
		}, true);
		commit.disabled = !self.canWrite || !current.nodes.length;
		var nodeCards = E('div', { class: 'sv-node-grid' }, current.nodes.map(function(node) {
			var radio = E('input', { type: 'radio', name: 'sv-node', value: node, disabled: !self.canWrite || null });
			radio.checked = self.draft.selected === node;
			radio.addEventListener('change', function() {
				self.draft.selected = node;
				self.dirty = true;
			});
			var state = current.running && node === current.settings.selected ? '当前出口' :
				node === current.preferredNode ? '已保存' : '';
			return E('label', { class: 'sv-node' }, [
				radio, E('strong', {}, node), state ? tag(state, 'ok') : ''
			]);
		}));
		self.content.replaceChildren(
			E('section', { class: 'sv-card' }, [
				E('div', { class: 'sv-section-head' }, [
					E('div', {}, [
						E('div', { class: 'sv-inline' }, [E('h3', {}, 'Clash 兼容订阅'), tag(current.imported ? '已导入' : '待导入', current.imported ? 'ok' : '')]),
						E('span', { class: 'sv-muted' }, current.imported ?
							current.nodes.length + ' 个节点 · 上次成功更新 ' + timestamp(current.refreshed) : '导入订阅后可选择默认出口。')
					]),
					E('div', { class: 'sv-actions' }, [refresh, open])
				]),
				self.subscriptionError ? E('div', { class: 'sv-notice sv-notice-warning', role: 'status' }, [
					E('strong', {}, '刷新失败，保留上次成功导入的节点'),
					E('p', {}, self.subscriptionError)
				]) : ''
			]),
			E('div', { class: 'sv-node-layout' }, [
				card('代理策略组', [
					E('div', { class: 'sv-active-group' }, [E('strong', {}, '默认代理'), tag('手动选择', 'info')])
				]),
				E('section', { class: 'sv-card' }, [
					E('div', { class: 'sv-section-head' }, [E('h3', {}, '出口节点'),
						current.nodes.length ? tag(current.nodes.length + ' 个', 'info') : '']),
					current.nodes.length ? nodeCards : emptyState('neutral', '暂无可选节点', '请先导入一份兼容订阅。'),
					current.nodes.length ? E('div', { class: 'sv-between sv-card-footer' }, [
						self.link('settings', '查看应用配置 →'), commit
					]) : ''
				])
			])
		);
	},

	subscriptionDialog: function(knownAddress) {
		var self = this;
		var address = E('input', { type: 'password', value: knownAddress || '', autocomplete: 'off', placeholder: 'https://…' });
		var error = E('p', { class: 'sv-error', role: 'alert' });
		var closed = false;
		var check = button('校验订阅 →', function() {
			var value = address.value.trim();
			if (!value.startsWith('https://')) {
				error.textContent = '请输入完整的 HTTPS 订阅地址。';
				return;
			}
			check.disabled = true;
			error.textContent = '';
			check.textContent = '校验中…';
			request('inspect', [self.status.revision, value]).then(function(data) {
				if (!closed && address.isConnected) self.confirmImport(data, value);
			}, function(err) {
				error.textContent = err.message;
				check.disabled = false;
				check.textContent = '校验订阅 →';
			});
		}, true);
		ui.showModal('导入 Clash 兼容订阅', [E('div', { class: 'sailvia sv-modal' }, [
			field('订阅地址', address), E('p', { class: 'sv-muted' }, '保存后隐藏完整地址。仅导入节点。'),
			error, E('div', { class: 'sv-actions sv-end' }, [button('取消', function() {
				closed = true;
				ui.hideModal();
			}), check])
		])]);
	},

	confirmImport: function(data, address) {
		var self = this;
		ui.showModal('校验结果', [E('div', { class: 'sailvia sv-modal' }, [
			E('div', { class: 'sv-notice sv-notice-ok' }, [E('strong', {}, '✓ 校验通过'),
				E('p', {}, '找到 ' + data.count + ' 个可导入节点。')]),
			E('div', { class: 'sv-actions sv-end' }, [
				button('返回修改', function() { self.subscriptionDialog(address); }),
				button('确认导入', function() {
					ui.hideModal();
					self.perform('import', [data.revision, data.token], '订阅已导入。请选择出口节点。', true);
				}, true)
			])
		])]);
	},

	renderRules: function() {
		var self = this;
		var rules = self.draft.rules;
		function change() { self.dirty = true; }
		var add = button('+ 新增规则', function() {
			rules.push({ kind: 'DOMAIN-SUFFIX', value: '', exit: 'direct', enabled: true });
			self.ruleIndex = rules.length - 1;
			change();
			self.renderRules();
		}, true);
		var preview = button('预览变更', function() { self.preview(); }, true);
		var fallback = select(exits, self.draft.default, function(ev) { self.draft.default = ev.target.value; change(); }, '默认策略');
		add.disabled = preview.disabled = fallback.disabled = !self.canWrite;
		var list = E('table', { class: 'sv-connections sv-rule-table' }, [
			E('thead', {}, E('tr', {}, ['顺序', '类型', '匹配值', '出口', '启用'].map(function(v) { return E('th', { scope: 'col' }, v); }))),
			E('tbody', {}, rules.map(function(rule, index) {
				var enabled = E('input', { type: 'checkbox', 'aria-label': '启用规则 ' + (index + 1), change: function(ev) {
					rule.enabled = ev.target.checked;
					change();
				} });
				enabled.checked = rule.enabled;
				enabled.disabled = !self.canWrite;
				return E('tr', { class: self.ruleIndex === index ? 'sv-selected' : '' }, [
					E('td', {}, String(index + 1)), E('td', {}, tag(rule.kind)),
					E('td', {}, button(rule.value || '填写匹配值', function() { self.ruleIndex = index; self.renderRules(); })),
					E('td', {}, tag(rule.exit === 'proxy' ? '默认代理' : '直连', rule.exit === 'proxy' ? 'info' : 'ok')), E('td', {}, enabled)
				]);
			}))
		]);
		var listPanel = E('section', { class: 'sv-card' }, [
			E('div', { class: 'sv-section-head' }, [
				E('div', {}, [E('h3', {}, '分流规则'), E('p', { class: 'sv-muted' }, '按列表顺序采用首条命中规则。')]), add
			]),
			rules.length ? E('div', { class: 'sv-table' }, list) : E('p', { class: 'sv-empty' }, '尚未设置规则'),
			E('div', { class: 'sv-between sv-rule-default' }, [field('未命中时', fallback), preview])
		]);
		var position = self.ruleIndex;
		var rule = rules[position];
		if (!rule) {
			self.content.replaceChildren(listPanel);
			return;
		}
		var cells = list.tBodies[0].rows[position].cells;
		var kind = select(ruleTypes, rule.kind, function(ev) {
			rule.kind = ev.target.value;
			cells[1].replaceChildren(tag(rule.kind));
			change();
		}, '规则类型');
		var value = E('input', { type: 'text', value: rule.value, placeholder: '填写域名、IPv4 网段或规则标识',
			input: function(ev) {
				rule.value = ev.target.value;
				cells[2].firstElementChild.textContent = rule.value || '填写匹配值';
				change();
			} });
		var target = select(exits, rule.exit, function(ev) {
			rule.exit = ev.target.value;
			cells[3].replaceChildren(tag(rule.exit === 'proxy' ? '默认代理' : '直连', rule.exit === 'proxy' ? 'info' : 'ok'));
			change();
		}, '规则出口');
		function move(to) {
			rules.splice(to, 0, rules.splice(position, 1)[0]);
			self.ruleIndex = to;
			change();
			self.renderRules();
		}
		var up = button('上移', function() { move(position - 1); });
		var down = button('下移', function() { move(position + 1); });
		var remove = button('删除规则', function() { rules.splice(position, 1); self.ruleIndex = null; change(); self.renderRules(); });
		[kind, value, target, remove].forEach(function(el) { el.disabled = !self.canWrite; });
		up.disabled = !self.canWrite || position === 0;
		down.disabled = !self.canWrite || position === rules.length - 1;
		var editor = card('规则 ' + (position + 1), [
			E('div', { class: 'sv-stack' }, [field('匹配类型', kind), field('匹配值', value), field('出口', target)]),
			E('div', { class: 'sv-actions sv-rule-default' }, [up, down, remove,
				button('返回列表', function() { self.ruleIndex = null; self.renderRules(); }, true)])
		]);
		self.content.replaceChildren(E('div', { class: 'sv-two-pane' }, [listPanel, editor]));
	},

	preview: function() {
		if (!this.draft.device) {
			var message = '请在设置与诊断中填写测试设备 IPv4 地址。';
			if (this.tab() === 'settings') this.note(message, true);
			else {
				this.navigationNotice = message;
				window.location.hash = 'settings';
			}
			return;
		}
		this.perform('preview', [this.draftRevision, this.draft]);
	},

	confirmApply: function(data) {
		var self = this;
		var locked = data.current.captureAvailable === false;
		function describe(settings) {
			var rules = settings.rules || [];
			return [
				facts([
					['测试设备', settings.device || '未设置'],
					['默认策略', settings.default === 'proxy' ? '默认代理' : '直连'],
					['选择节点', settings.selected || '未选择']
				]),
				rules.length ? E('ol', { class: 'sv-config-rules' }, rules.map(function(rule) {
					return E('li', {}, [rule.kind, rule.value || '未填写',
						rule.exit === 'proxy' ? '默认代理' : '直连', rule.enabled ? '启用' : '停用'].join(' · '));
				})) : E('p', { class: 'sv-muted' }, '暂无规则')
			];
		}
		ui.showModal(locked ? '配置预览' : data.current.activeRevision ? '应用前预览' : '首次启用与配置应用', [
			E('div', { class: 'sailvia sv-modal' }, [
				E('div', { class: 'sv-notice' }, [
					E('div', { class: 'sv-between' }, [
						E('strong', {}, data.proposed.device), tag(locked ? '仅预览' : '待接管', 'info')
					]),
					E('p', {}, locked ? '界面预览模式下流量接管已锁定。' : '确认后只接管这一台测试设备。')
				]),
				E('div', { class: 'sv-columns' }, [
					card('当前配置', describe(data.current.settings)),
					card('待应用配置 v' + data.revision, describe(data.proposed))
				]),
				E('div', { class: 'sv-actions sv-end' }, locked ? [button('关闭预览', ui.hideModal, true)] : [
					button('取消', ui.hideModal),
					button('确认启用', function() {
						ui.hideModal();
						self.perform('apply', [data.current.revision, data.proposed], '配置已应用，单设备接管已启用。');
					}, true)
				])
			])
		]);
	},

	renderSettings: function() {
		var self = this;
		var locked = self.status.captureAvailable === false;
		var device = E('input', { type: 'text', inputmode: 'decimal', value: self.draft.device, placeholder: '填写测试设备 IPv4 地址',
			disabled: !self.canWrite || null, input: function(ev) {
				self.draft.device = ev.target.value.trim();
				self.dirty = true;
				self.renderDiagnostic();
			} });
		var preview = button(locked ? '预览配置' : '预览并应用', function() { self.preview(); }, true);
		self.disableButton = button('停用接管', function() {
			self.perform('disable', [self.status.revision], '接管已停用。');
		});
		self.rollbackButton = button('恢复上一配置', function() {
			var current = self.status;
			ui.showModal('恢复配置 v' + current.previousRevision, [
				E('div', { class: 'sailvia sv-modal' }, [
					E('p', {}, '恢复上一份已应用的设备、规则与出口设置。'),
					E('div', { class: 'sv-actions sv-end' }, [
						button('取消', ui.hideModal),
						button('恢复', function() {
							ui.hideModal();
							self.perform('rollback', [current.revision], '已恢复上一配置。');
						}, true)
					])
				])
			]);
		});
		var reset = button('撤销未应用变更', function() {
			self.resetDraft();
			self.note('已重新载入当前配置。');
			self.draw();
		});
		preview.disabled = reset.disabled = !self.canWrite;
		self.scopeStatus = E('div');
		self.configStatus = E('div');
		self.diagnostic = E('div');
		self.content.replaceChildren(E('div', { class: 'sv-columns sv-settings' }, [
			E('div', { class: 'sv-stack' }, [
				card('接管范围', [
					self.scopeStatus,
					E('div', { class: 'sv-form' }, [field('测试设备 IPv4', device), preview, locked ? '' : self.disableButton])
				]),
				card('配置与恢复', [
					self.configStatus,
					E('div', { class: 'sv-actions sv-card-footer' }, [locked ? '' : self.rollbackButton, reset])
				])
			]),
			card('诊断日志', [self.diagnostic])
		]));
		self.renderDiagnostic();
	},

	renderDiagnostic: function() {
		var current = this.status;
		var locked = current.captureAvailable === false;
		var activeDevice = current.running ? current.settings.device : '';
		var pending = this.draft.device && this.draft.device !== activeDevice;
		this.disableButton.disabled = !this.canWrite || locked || !current.enabled;
		this.rollbackButton.disabled = !this.canWrite || locked || !current.previousRevision;
		this.scopeStatus.replaceChildren(
			facts([
				['当前接管', activeDevice ? tag('已接管 1 台', 'ok') : tag('已接管 0 台')],
				['在用设备', activeDevice || '—'],
				['待应用设备', pending ? this.draft.device : '—']
			]),
			E('p', { class: 'sv-muted' }, locked ? '界面预览 · 接管锁定。' : '试用只接管一台固定 IPv4 设备。')
		);
		this.configStatus.replaceChildren(facts([
			['当前配置', current.activeRevision ? 'v' + current.activeRevision : '未应用'],
			['上一份配置', current.previousRevision ? 'v' + current.previousRevision : '暂无'],
			['核心版本', current.version || '未知']
		]));
		var conflict = locked ? '界面预览 · 接管锁定' : this.diagnosticError ? '暂不可用' :
			current.conflict || (this.diagnosticLoaded ? '未检测到已知冲突' : '正在检查');
		this.diagnostic.replaceChildren(
			facts([['接管冲突', conflict]]),
			this.diagnosticError ? emptyState('warning', '暂时无法读取诊断', this.diagnosticError) :
				current.lastError ? E('div', { class: 'sv-notice sv-notice-warning' }, [
					E('div', { class: 'sv-between' }, [
						E('strong', {}, current.lastError.stage),
						E('time', { class: 'sv-muted', datetime: current.lastError.at }, timestamp(current.lastError.at))
					]),
					E('p', {}, current.lastError.message)
				]) : E('p', { class: 'sv-muted' }, '暂无错误记录')
		);
	},

	clearFilters: function() {
		this.filters = { source: '', target: '', exit: '' };
		this.selected = '';
		this.targetFilter.value = '';
		this.renderConnectionList();
	},

	renderConnections: function() {
		var self = this;
		self.connectionList = E('div');
		self.targetFilter = E('input', { type: 'search', class: 'sv-target', 'aria-label': '搜索目标域名或 IP',
			placeholder: '搜索目标域名或 IP', value: self.filters.target, input: function(ev) {
				self.filters.target = ev.target.value;
				self.renderConnectionList();
			} });
		self.sourcePicker = select([['', '全部设备']], '', function(ev) {
			self.filters.source = ev.target.value;
			self.renderConnectionList();
		}, '来源设备');
		self.exitPicker = select([['', '全部出口']], '', function(ev) {
			self.filters.exit = ev.target.value;
			self.renderConnectionList();
		}, '筛选出口');
		var pause = button(self.paused ? '恢复刷新' : '暂停刷新', function() {
			self.paused = !self.paused;
			pause.textContent = self.paused ? '恢复刷新' : '暂停刷新';
			pause.setAttribute('aria-pressed', String(self.paused));
			self.renderConnectionList();
			if (!self.paused) self.update();
		});
		pause.setAttribute('aria-pressed', String(!!self.paused));
		self.connectionCount = E('span', { class: 'sv-tag sv-tag-info' });
		self.connectionCard = E('section', { class: 'sv-card sv-connection-card' }, [
			E('div', { class: 'sv-list-controls' }, [
				E('div', { class: 'sv-section-head' }, [E('div', { class: 'sv-inline' }, [
					E('h3', {}, '实时连接'), self.connectionCount
				]), pause]),
				E('div', { class: 'sv-form sv-filters' }, [
					self.targetFilter, self.sourcePicker, self.exitPicker,
					button('清除筛选', function() { self.clearFilters(); })
				])
			]),
			self.connectionList
		]);
		self.content.replaceChildren(self.connectionCard);
		self.renderConnectionList();
	},

	renderConnectionList: function() {
		var self = this;
		if (!self.connectionList) return;
		var active = document.activeElement;
		var focusKey = self.connectionList.contains(active) ? active.getAttribute('data-focus-key') : null;
		var connections = self.feed.rows;
		function options(picker, values, empty, selected) {
			var unique = Array.from(new Set(selected ? values.concat(selected) : values)).sort();
			var options = ['', ...unique.filter(Boolean)].map(function(value) {
				return E('option', { value: value }, value || empty);
			});
			var previous = Array.from(picker.options).map(function(option) { return option.value; });
			if (previous.join('\n') !== options.map(function(option) { return option.value; }).join('\n'))
				picker.replaceChildren(...options);
			picker.value = selected;
		}
		options(self.sourcePicker, connections.map(function(row) { return row.sourceIp; }), '全部设备', self.filters.source);
		options(self.exitPicker, connections.map(exitName), '全部出口', self.filters.exit);
		var targetQuery = self.filters.target.trim().toLowerCase();
		var rows = connections.filter(function(row) {
			var target = [row.targetHost, row.targetIp].filter(Boolean).join(' ').toLowerCase();
			return (!self.filters.source || row.sourceIp === self.filters.source) &&
				target.indexOf(targetQuery) >= 0 &&
				(!self.filters.exit || exitName(row) === self.filters.exit);
		});
		self.connectionCount.hidden = self.feed.state !== 'fresh';
		self.connectionCount.textContent = rows.length + ' / ' + connections.length;
		var index = rows.findIndex(function(row) { return row.id === self.selected; });
		var detail = rows[index];
		var show = function(row) {
			var previous = self.selected;
			self.selected = row ? row.id : '';
			self.renderConnectionList();
			if (row) self.detailsTitle.focus();
			else self.focusConnection('row:' + previous) || self.targetFilter.focus();
		};
		var table = E('table', { class: 'sv-connections sv-live-table' }, [
			E('thead', {}, E('tr', {}, ['目标地址', '命中规则', '策略组', '实际出口', '连接流量'].map(function(name) {
				return E('th', { scope: 'col' }, name);
			}))),
			E('tbody', {}, rows.map(function(row) {
				var title = [
					E('strong', {}, endpoint(row.targetHost || row.targetIp, row.targetPort)),
					tag(row.protocol || '未知'),
					E('span', { class: 'sv-mobile sv-mobile-meta' }, [
						E('span', {}, (row.sourceIp || '未知') + ' → ' + exitName(row)),
						E('span', { class: 'sv-bytes' }, '↓ ' + size(row.download) + '　 ↑ ' + size(row.upload) + '　 ' + elapsed(row.start))
					])
				];
				var open = E('button', { type: 'button', class: 'sv-row-open', 'data-focus-key': 'row:' + row.id,
					'aria-expanded': String(row.id === self.selected), click: function() { show(row); } }, title);
				return E('tr', { class: row.id === self.selected ? 'sv-selected' : '' }, [
					E('td', {}, open), E('td', {}, ruleName(row)), E('td', {}, groupName(row)),
					E('td', {}, tag(exitName(row), row.exitKind === 'direct' ? 'ok' : row.exitKind === 'proxy' ? 'info' : '')),
					E('td', { class: 'sv-bytes' }, [E('span', {}, '↓ ' + size(row.download)), E('span', {}, '↑ ' + size(row.upload))])
				]);
			}))
		]);
		var list = E('div', { class: 'sv-list-panel' }, [
			rows.length ? E('div', { class: 'sv-table' }, table) : self.feedEmpty(connections.length > 0)
		]);
		var cols = E('div', { class: detail ? 'sv-inspector' : '' }, [list]);
		self.connectionCard.classList.toggle('sv-detail-open', !!detail);
		if (detail) {
			self.detailsTitle = E('h4', { tabindex: '-1', 'data-focus-key': 'detail' }, '连接详情');
			var back = button('返回列表', function() { show(null); });
			var previous = button('上一条', function() { show(rows[index - 1]); });
			var next = button('下一条', function() { show(rows[index + 1]); });
			[back, previous, next].forEach(function(control, n) { control.setAttribute('data-focus-key', 'detail:' + n); });
			previous.disabled = index === 0;
			next.disabled = index === rows.length - 1;
			cols.append(E('aside', { class: 'sv-detail', 'aria-label': '连接详情' }, [
				E('div', { class: 'sv-section-head' }, [self.detailsTitle, back]),
				E('div', { class: 'sv-between sv-preview-target' }, [
					E('div', {}, [E('small', { class: 'sv-muted' }, '目标地址'),
						E('p', {}, E('strong', {}, endpoint(detail.targetHost || detail.targetIp, detail.targetPort)))]),
					tag(detail.protocol || '未知')
				]),
				path(detail),
				facts([['下载', size(detail.download)], ['上传', size(detail.upload)], ['时长', elapsed(detail.start)]]),
				E('div', { class: 'sv-between sv-card-footer' }, [previous, E('span', {}, (index + 1) + ' / ' + rows.length), next])
			]));
		}
		self.connectionList.replaceChildren(cols, E('footer', { class: 'sv-connection-foot' }, [
			E('span', {}, 'Mihomo 运行数据 · 仅显示已观察到的流量'),
			E('span', {}, (self.paused ? '已暂停 · ' : '') + self.feedTime())
		]));
		if (focusKey && !self.focusConnection(focusKey)) self.targetFilter.focus();
	},

	focusConnection: function(key) {
		var node = Array.from(this.connectionList.querySelectorAll('[data-focus-key]')).find(function(element) {
			return element.getAttribute('data-focus-key') === key && element.getClientRects().length && !element.disabled;
		});
		if (node) node.focus({ preventScroll: true });
		return !!node;
	}
});
