'use strict';
'require view';
'require rpc';
'require poll';
'require ui';

var tabs = {
	overview: '概览', subscriptions: '订阅与节点', rules: '分流规则',
	connections: '实时连接', settings: '设置与诊断'
};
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
	return value ? new Date(value).toLocaleString() : '未知';
}

function elapsed(value) {
	if (!value) return '未知';
	var seconds = Math.max(0, Math.floor((Date.now() - Date.parse(value)) / 1000));
	return [Math.floor(seconds / 3600), Math.floor(seconds / 60) % 60, seconds % 60]
		.map(function(part) { return String(part).padStart(2, '0'); }).join(':');
}

function size(value) {
	if (value == null) return '未知';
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
	return row.exitKind === 'direct' ? '直连' : row.exit || '未知';
}

function groupName(row) {
	return row.policyGroup || (row.exitKind === 'direct' ? '不适用' : '未知');
}

function path(row) {
	return E('ol', { class: 'sv-path' }, [
		['来源设备', endpoint(row.sourceIp, row.sourcePort)],
		['命中规则', ruleName(row)],
		['策略组', groupName(row)],
		['实际出口', exitName(row)]
	].map(function(part) {
		return E('li', {}, [E('span', {}, part[0]), E('strong', {}, part[1])]);
	}));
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
		self.rows = [];
		self.selected = '';
		self.filters = { source: '', target: '', exit: '' };
		self.main = E('div');
		self.banner = E('div', { class: 'sv-feedback', role: 'status', 'aria-live': 'polite' });
		self.page = E('div', { class: 'sailvia' }, [E('link', { rel: 'stylesheet', href: L.resource('sailvia/style.css') }), self.banner, self.main]);
		if (data.error) {
			self.main.append(card('Sailvia', [E('p', {}, data.error), button('重新加载', function() { window.location.reload(); })]));
			return self.page;
		}
		self.canWrite = L.hasViewPermission();
		self.resetDraft();
		self.draw();
		window.addEventListener('hashchange', function() { self.selected = ''; self.draw(); self.update(); });
		poll.add(function() { return self.update(); }, 2);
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
		self.busy = true;
		self.note('正在处理…');
		return request(action, args).then(function(data) {
			if (action === 'preview') {
				self.note('');
				self.confirmApply(data);
				return;
			}
			self.status = data;
			if (!preserveDraft || !self.dirty) self.resetDraft();
			else self.draftRevision = data.revision;
			self.note(success || '');
			self.draw();
		}, function(error) { self.note(error.message, true); })
			.finally(function() { self.busy = false; });
	},

	update: function() {
		var self = this;
		var current = self.tab();
		if (self.busy || self.loading || (current === 'connections' && self.paused)) return Promise.resolve();
		self.loading = true;
		var action = current === 'connections' || current === 'overview' ? 'connections' : 'status';
		return Promise.all([request(current === 'settings' ? 'diagnostics' : 'status'),
			action === 'connections' ? request(action) : Promise.resolve(null)])
			.then(function(values) {
				if (current !== self.tab() || self.busy) return;
				self.status = values[0];
				if (!self.dirty && self.draftRevision !== self.status.revision) self.resetDraft();
				if (values[1] && !self.paused) {
					self.rows = values[1].connections;
					self.available = values[1].available;
					self.updated = new Date();
					self.feedError = '';
				}
				if (current === 'overview') self.renderOverview();
				else if (current === 'connections' && !self.paused) self.renderConnectionList();
				else if (current === 'settings' && self.diagnostic) self.renderDiagnostic();
				if (self.health) self.health.textContent = self.status.captureAvailable === false ? '界面预览 · 接管锁定' : (self.status.running ? '● 服务运行中' : '○ 服务已停用');
			}, function(error) {
				if (action === 'connections' && current === self.tab()) {
					self.feedError = error.message;
					self.rows = [];
					if (current === 'connections' && !self.paused) self.renderConnectionList();
					else if (current === 'overview') self.renderOverview();
				}
			}).finally(function() { self.loading = false; });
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
		self.health = E('span', { class: 'sv-health' }, self.status.captureAvailable === false ? '界面预览 · 接管锁定' : (self.status.running ? '● 服务运行中' : '○ 服务已停用'));
		self.content = E('div', { class: 'sv-content' });
		self.main.replaceChildren(E('div', { class: 'sv-top' }, [
			E('strong', { class: 'sv-brand' }, [ E('img', { src: L.resource('sailvia/logo.svg'), alt: '' }), 'Sailvia' ]),
			nav, compactNav, self.health
		]), self.content);
		switch (current) {
			case 'overview': self.renderOverview(); break;
			case 'subscriptions': self.renderSubscriptions(); break;
			case 'rules': self.renderRules(); break;
			case 'connections': self.renderConnections(); break;
			case 'settings': self.renderSettings(); break;
		}
	},

	renderOverview: function() {
		var latest = this.rows[0];
		var current = this.status;
		var metric = function(label, value) {
			return E('div', {}, [E('span', {}, label), E('strong', {}, value)]);
		};
		var initial = !current.activeRevision;
		var live = card('实时连接', [
			this.link('connections', '查看全部连接'),
			this.feedError ? E('p', {}, this.feedError) : latest && current.running ?
				E('div', {}, [E('h4', {}, endpoint(latest.targetHost || latest.targetIp, latest.targetPort)), path(latest)]) :
				E('p', { class: 'sv-empty' }, current.running ? '暂无已接管的活动连接' : '尚未接管设备')
		], 'sv-live');
		var metrics = E('section', { class: 'sv-card sv-metrics', 'aria-label': '运行状态' }, [
				metric('运行时长', current.running ? elapsed(current.started) : '已停用'),
				metric('接管设备', current.running ? '1 台' : '0 台'),
				metric('当前配置', current.activeRevision ? 'v' + current.activeRevision : '待应用'),
				metric('代理核心', current.version ? 'Mihomo ' + current.version : 'Mihomo')
			]);
		if (initial) {
			this.content.replaceChildren(metrics, E('div', { class: 'sv-two-pane' }, [
				card('先用一台设备验证分流', [
					E('ol', { class: 'sv-steps' }, [
						['导入订阅', '从 Clash 兼容订阅导入节点', 'subscriptions'],
						['选择出口', '为默认代理组选择一个节点', 'subscriptions'],
						['配置分流规则', '设置匹配顺序和默认策略', 'rules'],
						['选择测试设备', '预览、确认并启用单设备接管', 'settings']
					].map(function(step, index) {
						return E('li', {}, [E('span', { class: 'sv-badge' }, String(index + 1)),
							E('div', {}, [E('strong', {}, step[0]), E('small', {}, step[1])]),
							E('a', { href: '#' + step[2] }, step[0] + ' →')]);
					}))
				]),
				E('div', { class: 'sv-stack' }, [live, card('启用前须知', [
					E('p', {}, '试用仅接管一台设备。其他设备和 LuCI 管理访问沿用原有通道。'),
					E('p', {}, '遇到已知接管冲突时会停止启用。')
				])])
			]));
			return;
		}
		this.content.replaceChildren(metrics, live, E('div', { class: 'sv-columns' }, [
				card('快捷入口', [E('ul', { class: 'sv-links' }, [
					E('li', {}, this.link('subscriptions', '订阅与节点 · 选择出口')),
					E('li', {}, this.link('rules', '分流规则 · 编辑规则')),
					E('li', {}, this.link('settings', '接管范围 · 试用与应用'))
				])]),
				card('最近错误', [E('p', {}, current.lastError ?
					current.lastError.stage + ' · ' + current.lastError.message : '暂无错误'), this.link('settings', '查看诊断')])
			])
		);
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
			return E('label', { class: 'sv-node' }, [radio, E('strong', {}, node),
				node === current.settings.selected ? E('span', { class: 'sv-green' }, '当前') : E('span')]);
		}));
		self.content.replaceChildren(
			E('section', { class: 'sv-card sv-between' }, [
				E('div', {}, [E('h3', {}, 'Clash 兼容订阅'),
					E('span', { class: 'sv-muted' }, current.imported ? current.nodes.length + ' 个节点 · 更新于 ' + timestamp(current.refreshed) : '尚未导入订阅')]),
				E('div', { class: 'sv-actions' }, [open, refresh])
			]),
			E('div', { class: 'sv-node-layout' }, [
				card('代理策略组', [E('div', { class: 'sv-active-group' }, [E('strong', {}, '默认代理'), E('span', { class: 'sv-badge' }, '内置')]),
					E('p', { class: 'sv-muted' }, '为代理规则选择一个实际出口。')]),
				card('出口节点', [current.nodes.length ? nodeCards : E('p', { class: 'sv-empty' }, '导入订阅后可选择出口。'),
					E('div', { class: 'sv-between' }, [self.link('settings', '预览并应用节点列表 →'), commit])])
			])
		);
	},

	subscriptionDialog: function(knownAddress) {
		var self = this;
		var address = E('input', { type: 'password', value: knownAddress || '', autocomplete: 'off', placeholder: 'https://…' });
		var error = E('p', { class: 'sv-error', role: 'alert' });
		var check = button('校验订阅 →', function() {
			var value = address.value.trim();
			if (!value.startsWith('https://')) {
				error.textContent = '请输入完整的 HTTPS 订阅地址。';
				return;
			}
			check.disabled = true;
			error.textContent = '正在读取订阅并校验节点…';
			request('inspect', [self.status.revision, value]).then(function(data) {
				self.confirmImport(data, value);
			}, function(err) {
				error.textContent = err.message;
				check.disabled = false;
			});
		}, true);
		ui.showModal('导入订阅', [E('div', { class: 'sailvia sv-modal' }, [
			E('h3', {}, 'Clash 兼容订阅'),
			field('订阅地址', address), E('p', { class: 'sv-muted' }, '保存后隐藏完整地址。仅导入节点。'),
			error, E('div', { class: 'sv-actions sv-end' }, [button('取消', ui.hideModal), check])
		])]);
	},

	confirmImport: function(data, address) {
		var self = this;
		ui.showModal('校验结果', [E('div', { class: 'sailvia sv-modal' }, [
			E('div', { class: 'sv-notice sv-green' }, [E('strong', {}, '✓ 校验通过'),
				E('p', {}, '找到 ' + data.count + ' 个可导入节点。')]),
			E('ul', { class: 'sv-checks' }, ['已读取订阅', '格式兼容 Clash', '已校验出口节点']
				.map(function(label) { return E('li', {}, '✓ ' + label); })),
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
					E('td', {}, String(index + 1)), E('td', {}, rule.kind),
					E('td', {}, button(rule.value || '填写匹配值', function() { self.ruleIndex = index; self.renderRules(); })),
					E('td', {}, rule.exit === 'proxy' ? '代理' : '直连'), E('td', {}, enabled)
				]);
			}))
		]);
		var listPanel = card('分流规则', [
			E('div', { class: 'sv-between' }, [E('p', { class: 'sv-muted' }, '按列表顺序采用首条命中规则。'), add]),
			rules.length ? E('div', { class: 'sv-table' }, list) : E('p', { class: 'sv-empty' }, '尚未设置规则'),
			E('div', { class: 'sv-between sv-rule-default' }, [field('未命中时', fallback), preview])
		]);
		var position = self.ruleIndex;
		var rule = rules[position];
		if (!rule) {
			self.content.replaceChildren(listPanel);
			return;
		}
		var kind = select(ruleTypes, rule.kind, function(ev) { rule.kind = ev.target.value; change(); }, '规则类型');
		var value = E('input', { type: 'text', value: rule.value, placeholder: '例如 example.org 或 192.0.2.0/24',
			input: function(ev) { rule.value = ev.target.value; change(); } });
		var target = select(exits, rule.exit, function(ev) { rule.exit = ev.target.value; change(); }, '规则出口');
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
			this.note('请在设置与诊断中填写测试设备 IPv4 地址。', true);
			window.location.hash = 'settings';
			return;
		}
		this.perform('preview', [this.draftRevision, this.draft]);
	},

	confirmApply: function(data) {
		var self = this;
		function describe(settings) {
			return E('div', {}, [
				E('p', {}, '测试设备 · ' + (settings.device || '未设置')),
				E('p', {}, '默认策略 · ' + (settings.default === 'proxy' ? '代理' : '直连')),
				E('p', {}, '选择节点 · ' + (settings.selected || '未选择')),
				E('ol', {}, (settings.rules || []).map(function(rule) {
					return E('li', {}, [rule.kind, rule.value || '未填写', rule.exit === 'proxy' ? '代理' : '直连', rule.enabled ? '启用' : '停用'].join(' · '));
				}))
			]);
		}
		ui.showModal(data.current.activeRevision ? '应用前预览' : '首次启用与配置应用', [
			E('div', { class: 'sailvia' }, E('div', { class: 'sv-notice' }, [
				E('strong', {}, data.proposed.device + ' · 待接管'),
				E('p', {}, '仅接管这台测试设备。其他设备和 LuCI 管理访问沿用原有通道。')
			])),
			E('div', { class: 'sailvia sv-columns sv-preview' }, [
				card('当前配置', [describe(data.current.settings)]),
				card('待应用配置 v' + data.revision, [describe(data.proposed)])
			]),
			E('div', { class: 'sailvia sv-actions sv-end' }, data.current.captureAvailable === false ?
				[E('span', {}, '界面预览模式下流量接管已锁定。'), button('关闭预览', ui.hideModal, true)] : [
					button('取消', ui.hideModal),
					button('确认启用', function() {
						ui.hideModal();
						self.perform('apply', [data.current.revision, data.proposed], '配置已应用，单设备接管已启用。');
					}, true)
				])
		]);
	},

	renderSettings: function() {
		var self = this;
		var current = this.status;
		var device = E('input', { type: 'text', inputmode: 'decimal', value: self.draft.device, placeholder: '192.0.2.28',
			disabled: !self.canWrite || null, input: function(ev) { self.draft.device = ev.target.value.trim(); self.dirty = true; } });
		var preview = button('预览并应用', function() { self.preview(); }, true);
		var disable = button('停用接管', function() {
			self.perform('disable', [current.revision], '接管已停用。');
		});
		var rollback = button('恢复上一配置', function() {
			ui.showModal('恢复配置 v' + current.previousRevision, [
				E('p', {}, '恢复上一份已应用的设备、规则与出口设置。'),
				button('取消', ui.hideModal),
				button('恢复', function() {
					ui.hideModal();
					self.perform('rollback', [current.revision], '已恢复上一配置。');
				}, true)
			]);
		});
		var reset = button('撤销未应用变更', function() {
			self.resetDraft();
			self.note('已重新载入当前配置。');
			self.draw();
		});
		preview.disabled = !self.canWrite;
		disable.disabled = !self.canWrite || !current.enabled;
		rollback.disabled = !self.canWrite || !current.previousRevision;
		self.diagnostic = E('div');
		self.content.replaceChildren(E('div', { class: 'sv-columns' }, [
			E('div', { class: 'sv-stack' }, [
				card('接管范围', [
					E('p', { class: 'sv-muted' }, '先为一台 LAN 测试设备指定固定 IPv4 地址。'),
					E('div', { class: 'sv-notice' }, [
						E('strong', {}, current.running ? '已接管 1 台' : '已接管 0 台'),
						E('p', {}, '其他设备和 LuCI 管理访问沿用原有通道。')
					]),
					E('div', { class: 'sv-form' }, [field('测试设备 IPv4', device), preview, disable])
				]),
				card('配置与恢复', [
					E('p', {}, current.activeRevision ? '当前配置 v' + current.activeRevision : '尚未应用配置'),
					E('div', { class: 'sv-actions' }, [rollback, reset])
				])
			]),
			card('设置与诊断', [self.diagnostic])
		]));
		self.renderDiagnostic();
	},

	renderDiagnostic: function() {
		var current = this.status;
		this.diagnostic.replaceChildren(
			E('p', {}, '运行配置 · ' + (current.activeRevision ? 'v' + current.activeRevision : '未应用')),
			E('p', {}, '核心版本 · ' + (current.version || '未知')),
			E('p', {}, '接管冲突 · ' + (current.captureAvailable === false ? '界面预览 · 不检查接管环境' : (current.conflict || '当前未检测到已知冲突'))),
			E('section', { class: 'sv-notice' }, [
				E('strong', {}, current.lastError ? current.lastError.stage : '最近一次应用'),
				E('p', {}, current.lastError ? current.lastError.message : (current.running ? '健康检查通过，配置正在生效。' : '服务当前停用。')),
				current.lastError ? E('time', { class: 'sv-muted', datetime: current.lastError.at }, timestamp(current.lastError.at)) : E('span')
			])
		);
	},

	renderConnections: function() {
		var self = this;
		self.connectionList = E('div');
		var target = E('input', { type: 'search', class: 'sv-target', 'aria-label': '搜索目标域名或 IP',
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
			if (!self.paused) self.update();
		});
		var clear = button('清除筛选', function() {
			self.filters = {source:'', target:'', exit:''};
			self.selected = '';
			target.value = '';
			self.renderConnectionList();
		});
		self.connectionCard = E('section', { class: 'sv-card sv-connection-card' }, [
			E('div', { class: 'sv-list-controls' }, [
				E('div', { class: 'sv-between' }, [E('h3', {}, '实时连接'), pause]),
				E('div', { class: 'sv-form sv-filters' }, [target, self.sourcePicker, self.exitPicker, clear])
			]),
			self.connectionList
		]);
		self.content.replaceChildren(self.connectionCard);
		self.renderConnectionList();
	},

	renderConnectionList: function() {
		var self = this;
		if (!self.connectionList) return;
		function options(picker, values, empty, selected) {
			var unique = Array.from(new Set(selected ? values.concat(selected) : values)).sort();
			picker.replaceChildren(E('option', { value: '' }, empty),
				...unique.map(function(value) { return E('option', { value: value }, value); }));
			picker.value = selected;
		}
		options(self.sourcePicker, self.rows.map(function(row) { return row.sourceIp; }), '全部设备', self.filters.source);
		options(self.exitPicker, self.rows.map(exitName), '全部出口', self.filters.exit);
		var rows = self.rows.filter(function(row) {
			var target = (row.targetHost + ' ' + row.targetIp).toLowerCase();
			return (!self.filters.source || row.sourceIp === self.filters.source) &&
				target.indexOf(self.filters.target.trim().toLowerCase()) >= 0 &&
				(!self.filters.exit || exitName(row) === self.filters.exit);
		});
		var index = rows.findIndex(function(row) { return row.id === self.selected; });
		var detail = rows[index];
		var show = function(row) {
			self.selected = row ? row.id : '';
			self.renderConnectionList();
			if (row && self.detailsTitle) self.detailsTitle.focus();
		};
		var table = E('table', { class: 'sv-connections sv-live-table' }, [
			E('thead', {}, E('tr', {}, ['目标地址', '命中规则', '策略组', '实际出口', '连接流量'].map(function(name) { return E('th', { scope: 'col' }, name); }))),
			E('tbody', {}, rows.map(function(row) {
				var name = button(endpoint(row.targetHost || row.targetIp, row.targetPort), function() { show(row); });
				name.setAttribute('aria-expanded', row.id === self.selected);
				return E('tr', { class: row.id === self.selected ? 'sv-selected' : '' }, [
					E('td', {}, [name, E('small', { class: 'sv-desktop' }, row.protocol || '未知'),
						E('small', { class: 'sv-mobile' }, row.sourceIp + ' → ' + exitName(row)),
						E('small', { class: 'sv-mobile' }, '↓ ' + size(row.download) + '  ↑ ' + size(row.upload) + ' · ' + elapsed(row.start))]),
					E('td', {}, ruleName(row)), E('td', {}, groupName(row)),
					E('td', { class: row.exitKind === 'direct' ? 'sv-green' : '' }, exitName(row)),
					E('td', {}, '↓ ' + size(row.download) + '  ↑ ' + size(row.upload))
				]);
			}))
		]);
		var empty = self.feedError || (self.available ? '没有符合条件的活动连接' : '当前没有可观察的已接管流量');
		var list = E('div', { class: 'sv-list-panel' }, [
			E('p', { class: 'sv-muted' }, rows.length + ' / ' + self.rows.length + ' 条活动连接'),
			E('div', { class: 'sv-table' }, rows.length ? table : E('p', { class: 'sv-empty' }, empty))
		]);
		var cols = E('div', { class: detail ? 'sv-inspector' : '' }, [list]);
		self.connectionCard.classList.toggle('sv-detail-open', !!detail);
		if (detail) {
			self.detailsTitle = E('h4', { tabindex: '-1' }, '连接详情');
			var previous = button('上一条', function() { show(rows[index - 1]); });
			var next = button('下一条', function() { show(rows[index + 1]); });
			previous.disabled = index === 0;
			next.disabled = index === rows.length - 1;
			var traffic = [['下载', size(detail.download)], ['上传', size(detail.upload)], ['时长', elapsed(detail.start)]];
			cols.append(E('aside', { class: 'sv-detail', 'aria-label': '连接详情' }, [
				E('div', { class: 'sv-between' }, [self.detailsTitle, button('返回列表', function() { show(null); })]),
				E('div', { class: 'sv-between' }, [
					E('div', {}, [E('small', { class: 'sv-muted' }, '目标地址'),
						E('h4', {}, endpoint(detail.targetHost || detail.targetIp, detail.targetPort))]),
					E('span', { class: 'sv-badge' }, detail.protocol || '未知')
				]),
				path(detail), E('dl', { class: 'sv-traffic' }, traffic.map(function(metric) {
					return E('div', {}, [E('dt', {}, metric[0]), E('dd', {}, metric[1])]);
				})),
				E('div', { class: 'sv-between' }, [previous, E('span', {}, (index + 1) + ' / ' + rows.length), next])
			]));
		}
		self.connectionList.replaceChildren(cols, E('p', { class: 'sv-muted sv-connection-foot' },
			'路径来自 Mihomo 运行数据' + (self.updated ? ' · 更新于 ' + self.updated.toLocaleTimeString() : '') + ' · 不保存历史'));
	}
});
