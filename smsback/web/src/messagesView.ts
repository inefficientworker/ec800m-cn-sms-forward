import { buildExportUrl, fetchSMS } from './api.ts';
import {
  formatCompactTime,
  formatFullTime,
  parseHighlightTerms,
  renderHighlightedText,
  renderSmsContent,
} from './text.ts';
import type { DirectionFilter, FilterState, SMS, SearchScope, SortField } from './types.ts';

export interface MessagesViewDeps {
  onOpenDetail: (sms: SMS) => void;
  onReplyPeer: (peer: string) => void;
  onOpenConversation: (peer: string) => void;
  onDeleteBatch: (ids: number[], label: string) => Promise<void>;
  onCopyText: (text: string, label: string) => Promise<void>;
  onToast: (message: string, kind: 'success' | 'error' | 'info') => void;
}

export interface MessagesViewController {
  reload(): Promise<void>;
  filterByPeer(peer: string): void;
  focusSearch(): void;
  getState(): FilterState;
}

function defaultState(): FilterState {
  return {
    q: '',
    exclude: '',
    scope: 'all',
    direction: 'all',
    peer: '',
    peerExact: false,
    from: null,
    to: null,
    quickRange: 'all',
    sort: 'time',
    order: 'desc',
    limit: 50,
    offset: 0,
  };
}

function toDatetimeLocalValue(unixSec: number | null): string {
  if (unixSec === null) return '';
  const d = new Date(unixSec * 1000);
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function fromDatetimeLocalValue(val: string): number | null {
  if (!val.trim()) return null;
  const ms = Date.parse(val);
  return Number.isNaN(ms) ? null : Math.floor(ms / 1000);
}

export function initMessagesView(deps: MessagesViewDeps): MessagesViewController {
  const state = defaultState();
  let currentItems: SMS[] = [];
  let currentTotal = 0;
  const selectedIds = new Set<number>();

  const searchInput = document.getElementById('search-input') as HTMLInputElement;
  const dirButtons = document.querySelectorAll<HTMLButtonElement>('[data-dir]');
  const rangeButtons = document.querySelectorAll<HTMLButtonElement>('[data-range]');
  const btnAdvanced = document.getElementById('btn-advanced') as HTMLButtonElement;
  const advancedPanel = document.getElementById('advanced-panel') as HTMLFormElement;
  const filterPeer = document.getElementById('filter-peer') as HTMLInputElement;
  const filterPeerExact = document.getElementById('filter-peer-exact') as HTMLInputElement;
  const filterScope = document.getElementById('filter-scope') as HTMLSelectElement;
  const filterExclude = document.getElementById('filter-exclude') as HTMLInputElement;
  const filterFrom = document.getElementById('filter-from') as HTMLInputElement;
  const filterTo = document.getElementById('filter-to') as HTMLInputElement;
  const btnResetFilters = document.getElementById('btn-reset-filters') as HTMLButtonElement;
  const btnRefresh = document.getElementById('btn-refresh') as HTMLButtonElement;
  const exportMenu = document.getElementById('export-menu') as HTMLElement;
  const activeChips = document.getElementById('active-chips') as HTMLElement;

  const bulkBar = document.getElementById('bulk-bar') as HTMLElement;
  const bulkCount = document.getElementById('bulk-count') as HTMLElement;
  const btnSelectPage = document.getElementById('btn-select-page') as HTMLButtonElement;
  const btnClearSelection = document.getElementById('btn-clear-selection') as HTMLButtonElement;
  const btnBulkDelete = document.getElementById('btn-bulk-delete') as HTMLButtonElement;

  const checkAll = document.getElementById('check-all') as HTMLInputElement;
  const smsTable = document.getElementById('sms-table') as HTMLTableElement;
  const smsTbody = document.getElementById('sms-tbody') as HTMLTableSectionElement;
  const emptyState = document.getElementById('messages-empty') as HTMLElement;
  const srStatus = document.getElementById('sr-status') as HTMLElement;

  const pageSummary = document.getElementById('page-summary') as HTMLElement;
  const pageSizeSelect = document.getElementById('page-size') as HTMLSelectElement;
  const btnPrevPage = document.getElementById('btn-prev-page') as HTMLButtonElement;
  const btnNextPage = document.getElementById('btn-next-page') as HTMLButtonElement;
  const pageIndicator = document.getElementById('page-indicator') as HTMLElement;

  let searchTimer: number | undefined;

  function syncControlsFromState(): void {
    searchInput.value = state.q;
    filterPeer.value = state.peer;
    filterPeerExact.checked = state.peerExact;
    filterScope.value = state.scope;
    filterExclude.value = state.exclude;
    filterFrom.value = toDatetimeLocalValue(state.from);
    filterTo.value = toDatetimeLocalValue(state.to);

    dirButtons.forEach((btn) => {
      btn.classList.toggle('is-active', btn.dataset.dir === state.direction);
    });
    rangeButtons.forEach((btn) => {
      btn.classList.toggle('is-active', btn.dataset.range === state.quickRange);
    });

    smsTable.querySelectorAll<HTMLTableCellElement>('thead th[data-sort]').forEach((th) => {
      if (th.dataset.sort === state.sort) {
        th.setAttribute('aria-sort', state.order === 'asc' ? 'ascending' : 'descending');
      } else {
        th.removeAttribute('aria-sort');
      }
    });
  }

  function renderChips(): void {
    activeChips.textContent = '';
    const chips: Array<{ label: string; clear: () => void }> = [];

    if (state.q.trim()) {
      chips.push({ label: `搜索: ${state.q.trim()}`, clear: () => { state.q = ''; } });
    }
    if (state.direction !== 'all') {
      chips.push({
        label: `方向: ${state.direction === 'receive' ? '收件' : '发件'}`,
        clear: () => { state.direction = 'all'; },
      });
    }
    if (state.peer.trim()) {
      chips.push({
        label: `号码${state.peerExact ? '(精确)' : ''}: ${state.peer.trim()}`,
        clear: () => { state.peer = ''; state.peerExact = false; },
      });
    }
    if (state.scope !== 'all') {
      chips.push({
        label: `范围: ${state.scope === 'content' ? '仅正文' : '仅号码'}`,
        clear: () => { state.scope = 'all'; },
      });
    }
    if (state.exclude.trim()) {
      chips.push({ label: `排除: ${state.exclude.trim()}`, clear: () => { state.exclude = ''; } });
    }
    if (state.from !== null || state.to !== null) {
      const fromText = state.from !== null ? formatFullTime(state.from) : '不限';
      const toText = state.to !== null ? formatFullTime(state.to) : '至今';
      chips.push({
        label: `时间: ${fromText} ~ ${toText}`,
        clear: () => { state.from = null; state.to = null; state.quickRange = 'all'; },
      });
    }

    if (chips.length === 0) {
      activeChips.hidden = true;
      return;
    }

    activeChips.hidden = false;
    for (const c of chips) {
      const span = document.createElement('span');
      span.className = 'chip';
      span.appendChild(document.createTextNode(c.label));
      const rm = document.createElement('button');
      rm.type = 'button';
      rm.textContent = '×';
      rm.setAttribute('aria-label', `清除 ${c.label}`);
      rm.addEventListener('click', () => {
        c.clear();
        state.offset = 0;
        syncControlsFromState();
        void reload();
      });
      span.appendChild(rm);
      activeChips.appendChild(span);
    }
  }

  function updateBulkUI(): void {
    const count = selectedIds.size;
    bulkBar.hidden = count === 0;
    bulkCount.textContent = `已选 ${count} 条`;

    const allOnPageSelected =
      currentItems.length > 0 && currentItems.every((item) => selectedIds.has(item.id));
    checkAll.checked = allOnPageSelected;
    checkAll.indeterminate = !allOnPageSelected && currentItems.some((item) => selectedIds.has(item.id));
  }

  function renderRows(): void {
    smsTbody.textContent = '';
    const terms = parseHighlightTerms(state.q);

    if (currentItems.length === 0) {
      emptyState.hidden = false;
      updateBulkUI();
      return;
    }
    emptyState.hidden = true;

    for (const item of currentItems) {
      const tr = document.createElement('tr');
      if (selectedIds.has(item.id)) {
        tr.classList.add('is-selected');
      }

      // Checkbox
      const tdCheck = document.createElement('td');
      tdCheck.className = 'col-check';
      const cb = document.createElement('input');
      cb.type = 'checkbox';
      cb.checked = selectedIds.has(item.id);
      cb.setAttribute('aria-label', `选择短信 #${item.id}`);
      cb.addEventListener('change', () => {
        if (cb.checked) {
          selectedIds.add(item.id);
          tr.classList.add('is-selected');
        } else {
          selectedIds.delete(item.id);
          tr.classList.remove('is-selected');
        }
        updateBulkUI();
      });
      tdCheck.appendChild(cb);
      tr.appendChild(tdCheck);

      // Direction
      const tdDir = document.createElement('td');
      tdDir.className = 'col-dir';
      const badge = document.createElement('span');
      badge.className = item.direction === 0 ? 'badge badge-rx' : 'badge badge-tx';
      badge.textContent = item.direction === 0 ? '收件' : '发件';
      tdDir.appendChild(badge);
      tr.appendChild(tdDir);

      // Peer
      const tdPeer = document.createElement('td');
      tdPeer.className = 'col-peer';
      const peerBtn = document.createElement('button');
      peerBtn.type = 'button';
      peerBtn.className = 'peer-link';
      peerBtn.title = `查看 ${item.peer} 的会话`;
      renderHighlightedText(peerBtn, item.peer, state.scope !== 'content' ? terms : []);
      peerBtn.addEventListener('click', () => deps.onOpenConversation(item.peer));
      tdPeer.appendChild(peerBtn);
      tr.appendChild(tdPeer);

      // Content
      const tdContent = document.createElement('td');
      tdContent.className = 'col-content';
      const cellBox = document.createElement('div');
      cellBox.className = 'content-cell';

      const snippet = document.createElement('div');
      snippet.className = 'content-snippet';
      renderSmsContent(snippet, item.content, {
        terms: state.scope !== 'peer' ? terms : [],
        onCopyNumber: (num) => void deps.onCopyText(num, `数字 ${num}`),
      });
      snippet.addEventListener('click', (e) => {
        if ((e.target as Element | null)?.closest('a, button')) return;
        deps.onOpenDetail(item);
      });
      cellBox.appendChild(snippet);

      tdContent.appendChild(cellBox);
      tr.appendChild(tdContent);

      // Time
      const tdTime = document.createElement('td');
      tdTime.className = 'col-time';
      const timeEl = document.createElement('time');
      timeEl.dateTime = new Date(item.time * 1000).toISOString();
      timeEl.title = formatFullTime(item.time);
      timeEl.textContent = formatCompactTime(item.time);
      tdTime.appendChild(timeEl);
      tr.appendChild(tdTime);

      // Length
      const tdLen = document.createElement('td');
      tdLen.className = 'col-len';
      tdLen.textContent = String(item.content.length);
      tr.appendChild(tdLen);

      // ID
      const tdId = document.createElement('td');
      tdId.className = 'col-id muted';
      tdId.textContent = `#${item.id}`;
      tr.appendChild(tdId);

      // Operations
      const tdOps = document.createElement('td');
      tdOps.className = 'col-ops';
      const ops = document.createElement('div');
      ops.className = 'row-ops';

      const btnView = document.createElement('button');
      btnView.type = 'button';
      btnView.className = 'btn btn-ghost btn-sm';
      btnView.textContent = '详情';
      btnView.addEventListener('click', () => deps.onOpenDetail(item));

      const btnReply = document.createElement('button');
      btnReply.type = 'button';
      btnReply.className = 'btn btn-ghost btn-sm';
      btnReply.textContent = '回复';
      btnReply.addEventListener('click', () => deps.onReplyPeer(item.peer));

      const btnDel = document.createElement('button');
      btnDel.type = 'button';
      btnDel.className = 'btn btn-ghost btn-sm';
      btnDel.textContent = '删除';
      btnDel.addEventListener('click', () => {
        void deps.onDeleteBatch([item.id], `确定要删除来自 ${item.peer} 的这条短信 (#${item.id}) 吗？`);
      });

      ops.append(btnView, btnReply, btnDel);
      tdOps.appendChild(ops);
      tr.appendChild(tdOps);

      smsTbody.appendChild(tr);
    }

    updateBulkUI();
  }

  function renderPagination(): void {
    const totalPages = Math.max(1, Math.ceil(currentTotal / state.limit));
    const currentPage = Math.floor(state.offset / state.limit) + 1;
    pageSummary.textContent = `共 ${currentTotal} 条`;
    pageIndicator.textContent = `${currentPage} / ${totalPages}`;
    btnPrevPage.disabled = currentPage <= 1;
    btnNextPage.disabled = currentPage >= totalPages;
  }

  async function reload(): Promise<void> {
    renderChips();
    try {
      const res = await fetchSMS(state);
      currentItems = res.items;
      currentTotal = res.total;
      // Drop selected IDs that are no longer present if table shrunk past offset
      if (state.offset > 0 && currentItems.length === 0 && currentTotal > 0) {
        state.offset = Math.max(0, Math.floor((currentTotal - 1) / state.limit) * state.limit);
        await reload();
        return;
      }
      renderRows();
      renderPagination();
    } catch (err) {
      deps.onToast(`加载短信失败: ${err instanceof Error ? err.message : String(err)}`, 'error');
    }
  }

  // Event bindings
  searchInput.addEventListener('input', () => {
    window.clearTimeout(searchTimer);
    searchTimer = window.setTimeout(() => {
      state.q = searchInput.value;
      state.offset = 0;
      void reload();
    }, 240);
  });

  dirButtons.forEach((btn) => {
    btn.addEventListener('click', () => {
      state.direction = (btn.dataset.dir ?? 'all') as DirectionFilter;
      state.offset = 0;
      syncControlsFromState();
      void reload();
    });
  });

  rangeButtons.forEach((btn) => {
    btn.addEventListener('click', () => {
      const range = (btn.dataset.range ?? 'all') as FilterState['quickRange'];
      state.quickRange = range;
      const now = new Date();
      if (range === 'all') {
        state.from = null;
        state.to = null;
      } else if (range === 'today') {
        const start = new Date(now.getFullYear(), now.getMonth(), now.getDate());
        state.from = Math.floor(start.getTime() / 1000);
        state.to = null;
      } else if (range === '7d') {
        state.from = Math.floor(Date.now() / 1000) - 7 * 86400;
        state.to = null;
      } else if (range === '30d') {
        state.from = Math.floor(Date.now() / 1000) - 30 * 86400;
        state.to = null;
      }
      state.offset = 0;
      syncControlsFromState();
      void reload();
    });
  });

  btnAdvanced.addEventListener('click', () => {
    const nextOpen = advancedPanel.hidden;
    advancedPanel.hidden = !nextOpen;
    btnAdvanced.setAttribute('aria-expanded', String(nextOpen));
  });

  advancedPanel.addEventListener('submit', (e) => {
    e.preventDefault();
    state.peer = filterPeer.value.trim();
    state.peerExact = filterPeerExact.checked;
    state.scope = filterScope.value as SearchScope;
    state.exclude = filterExclude.value.trim();
    state.from = fromDatetimeLocalValue(filterFrom.value);
    state.to = fromDatetimeLocalValue(filterTo.value);
    state.quickRange = state.from !== null || state.to !== null ? 'custom' : 'all';
    state.offset = 0;
    syncControlsFromState();
    void reload();
  });

  btnResetFilters.addEventListener('click', () => {
    Object.assign(state, defaultState(), { limit: state.limit });
    selectedIds.clear();
    syncControlsFromState();
    void reload();
  });

  btnRefresh.addEventListener('click', () => void reload());

  exportMenu.querySelectorAll<HTMLButtonElement>('[data-export]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const fmt = btn.dataset.export === 'json' ? 'json' : 'csv';
      const url = buildExportUrl(state, fmt);
      const a = document.createElement('a');
      a.href = url;
      a.download = '';
      document.body.appendChild(a);
      a.click();
      a.remove();
      if ('hidePopover' in exportMenu && typeof exportMenu.hidePopover === 'function') {
        exportMenu.hidePopover();
      }
      deps.onToast(`已开始导出 ${fmt.toUpperCase()} 文件`, 'info');
    });
  });

  // Sortable table headers
  smsTable.querySelectorAll<HTMLButtonElement>('.sort-btn').forEach((btn) => {
    btn.addEventListener('click', () => {
      const col = btn.dataset.sortCol as SortField | undefined;
      if (!col) return;
      if (state.sort === col) {
        state.order = state.order === 'desc' ? 'asc' : 'desc';
      } else {
        state.sort = col;
        state.order = col === 'peer' ? 'asc' : 'desc';
      }
      state.offset = 0;
      syncControlsFromState();
      srStatus.textContent = `已按${btn.textContent?.trim() ?? col}${state.order === 'asc' ? '升序' : '降序'}排列`;
      void reload();
    });
  });

  // Bulk selection
  checkAll.addEventListener('change', () => {
    if (checkAll.checked) {
      for (const item of currentItems) selectedIds.add(item.id);
    } else {
      for (const item of currentItems) selectedIds.delete(item.id);
    }
    renderRows();
  });

  btnSelectPage.addEventListener('click', () => {
    for (const item of currentItems) selectedIds.add(item.id);
    renderRows();
  });

  btnClearSelection.addEventListener('click', () => {
    selectedIds.clear();
    renderRows();
  });

  btnBulkDelete.addEventListener('click', async () => {
    const ids = Array.from(selectedIds);
    if (ids.length === 0) return;
    await deps.onDeleteBatch(ids, `确定要批量删除选中的 ${ids.length} 条短信吗？此操作不可撤销。`);
    selectedIds.clear();
    updateBulkUI();
  });

  // Pagination
  pageSizeSelect.addEventListener('change', () => {
    state.limit = Number(pageSizeSelect.value) || 50;
    state.offset = 0;
    void reload();
  });

  btnPrevPage.addEventListener('click', () => {
    state.offset = Math.max(0, state.offset - state.limit);
    void reload();
  });

  btnNextPage.addEventListener('click', () => {
    if (state.offset + state.limit < currentTotal) {
      state.offset += state.limit;
      void reload();
    }
  });

  syncControlsFromState();

  return {
    reload,
    filterByPeer(peer: string) {
      state.peer = peer;
      state.peerExact = true;
      state.offset = 0;
      syncControlsFromState();
      void reload();
    },
    focusSearch() {
      searchInput.focus();
      searchInput.select();
    },
    getState() {
      return { ...state };
    },
  };
}
