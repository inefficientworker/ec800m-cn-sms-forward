import { fetchConversations, fetchPeerMessages } from './api.ts';
import { countSmsSegments, formatCompactTime, formatFullTime, renderSmsContent } from './text.ts';
import type { ConversationSummary, DirectionFilter, SMS } from './types.ts';

export interface ConversationsViewDeps {
  onSendSMS: (peer: string, content: string) => Promise<void>;
  onDeleteBatch: (ids: number[], label: string) => Promise<void>;
  onFilterInMessages: (peer: string) => void;
  onCopyText: (text: string, label: string) => Promise<void>;
  onToast: (message: string, kind: 'success' | 'error' | 'info') => void;
}

export interface ConversationsViewController {
  reload(): Promise<void>;
  selectPeer(peer: string): Promise<void>;
}

export function initConversationsView(deps: ConversationsViewDeps): ConversationsViewController {
  const layout = document.getElementById('view-conversations') as HTMLElement;
  const searchInput = document.getElementById('conv-search') as HTMLInputElement;
  const dirSelect = document.getElementById('conv-dir') as HTMLSelectElement;
  const convList = document.getElementById('conv-list') as HTMLUListElement;
  const convEmpty = document.getElementById('conv-empty') as HTMLElement;

  const placeholder = document.getElementById('conv-placeholder') as HTMLElement;
  const activePane = document.getElementById('conv-active') as HTMLElement;
  const btnBack = document.getElementById('btn-conv-back') as HTMLButtonElement;
  const peerTitle = document.getElementById('thread-peer-title') as HTMLElement;
  const peerMeta = document.getElementById('thread-peer-meta') as HTMLElement;
  const btnFilterInMessages = document.getElementById('btn-thread-filter') as HTMLButtonElement;
  const threadMessages = document.getElementById('thread-messages') as HTMLElement;
  const threadPagination = document.getElementById('thread-pagination') as HTMLElement;
  const threadPageSummary = document.getElementById('thread-page-summary') as HTMLElement;
  const threadPageSize = document.getElementById('thread-page-size') as HTMLSelectElement;
  const btnThreadOlder = document.getElementById('btn-thread-older') as HTMLButtonElement;
  const threadPageIndicator = document.getElementById('thread-page-indicator') as HTMLElement;
  const btnThreadNewer = document.getElementById('btn-thread-newer') as HTMLButtonElement;

  const composerForm = document.getElementById('thread-composer') as HTMLFormElement;
  const threadInput = document.getElementById('thread-input') as HTMLTextAreaElement;
  const threadCharCount = document.getElementById('thread-char-count') as HTMLSpanElement;
  const btnSend = document.getElementById('btn-thread-send') as HTMLButtonElement;

  let conversations: ConversationSummary[] = [];
  let selectedPeer: string | null = null;
  let threadLimit = 50;
  let threadOffset = 0;
  let threadTotal = 0;
  let searchTimer: number | undefined;

  function updateCharCount(): void {
    const info = countSmsSegments(threadInput.value);
    threadCharCount.textContent = `${info.chars} 字 · ${info.segments} 条 (${info.encoding})`;
  }

  function renderSidebar(): void {
    convList.textContent = '';
    if (conversations.length === 0) {
      convEmpty.hidden = false;
      return;
    }
    convEmpty.hidden = true;

    for (const c of conversations) {
      const li = document.createElement('li');
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'conv-item' + (c.peer === selectedPeer ? ' is-active' : '');

      const top = document.createElement('div');
      top.className = 'conv-item-top';
      const peerSpan = document.createElement('span');
      peerSpan.className = 'conv-item-peer';
      peerSpan.textContent = c.peer;
      const timeSpan = document.createElement('span');
      timeSpan.className = 'conv-item-time';
      timeSpan.textContent = formatCompactTime(c.last_time);
      top.append(peerSpan, timeSpan);

      const snippet = document.createElement('div');
      snippet.className = 'conv-item-snippet';
      snippet.textContent = (c.last_direction === 1 ? '我: ' : '') + c.last_content;

      const counts = document.createElement('div');
      counts.className = 'conv-item-counts';
      counts.textContent = `共 ${c.total_count} 条 · 收 ${c.receive_count} / 发 ${c.send_count}`;

      btn.append(top, snippet, counts);
      btn.addEventListener('click', () => void selectPeer(c.peer));
      li.appendChild(btn);
      convList.appendChild(li);
    }
  }

  function renderThread(items: SMS[], scrollToBottom: boolean): void {
    threadMessages.textContent = '';
    for (const item of items) {
      const wrap = document.createElement('div');
      wrap.className = 'bubble-wrap ' + (item.direction === 0 ? 'is-rx' : 'is-tx');

      const bubble = document.createElement('div');
      bubble.className = 'bubble';

      const textNode = document.createElement('div');
      textNode.className = 'bubble-text';
      renderSmsContent(textNode, item.content, {
        onCopyNumber: (num) => void deps.onCopyText(num, `数字 ${num}`),
      });
      bubble.appendChild(textNode);

      const meta = document.createElement('div');
      meta.className = 'bubble-meta';
      const timeSpan = document.createElement('span');
      timeSpan.textContent = formatFullTime(item.time);

      const delBtn = document.createElement('button');
      delBtn.type = 'button';
      delBtn.className = 'btn btn-ghost btn-sm';
      delBtn.textContent = '删除';
      delBtn.addEventListener('click', () => {
        void deps.onDeleteBatch([item.id], `确定要删除这条短信 (#${item.id}) 吗？`);
      });

      meta.append(timeSpan, delBtn);
      wrap.append(bubble, meta);
      threadMessages.appendChild(wrap);
    }

    threadMessages.scrollTop = scrollToBottom ? threadMessages.scrollHeight : 0;
  }

  function renderThreadPagination(shownCount: number): void {
    if (threadTotal <= 0) {
      threadPagination.hidden = true;
      return;
    }
    threadPagination.hidden = false;
    const totalPages = Math.max(1, Math.ceil(threadTotal / threadLimit));
    const currentPage = Math.min(totalPages, Math.floor(threadOffset / threadLimit) + 1);
    const startIdx = threadOffset + 1;
    const endIdx = threadOffset + shownCount;
    threadPageSummary.textContent = `最近第 ${startIdx}-${endIdx} 条 / 共 ${threadTotal} 条`;
    threadPageIndicator.textContent = `${currentPage} / ${totalPages}`;
    btnThreadOlder.disabled = threadOffset + threadLimit >= threadTotal;
    btnThreadNewer.disabled = threadOffset <= 0;
  }

  async function loadThread(peer: string, scrollToBottom = true): Promise<void> {
    try {
      let res = await fetchPeerMessages(peer, threadLimit, threadOffset);
      if (res.total > 0 && threadOffset >= res.total) {
        const lastPage = Math.max(0, Math.floor((res.total - 1) / threadLimit));
        threadOffset = lastPage * threadLimit;
        res = await fetchPeerMessages(peer, threadLimit, threadOffset);
      }
      threadTotal = res.total;
      peerTitle.textContent = peer;
      peerMeta.textContent = `共 ${res.total} 条往来记录`;
      placeholder.hidden = true;
      activePane.hidden = false;
      layout.classList.add('is-thread-open');
      // API returns newest-first (order=desc); reverse to show chronological order in chat view
      renderThread(res.items.slice().reverse(), scrollToBottom);
      renderThreadPagination(res.items.length);
    } catch (err) {
      deps.onToast(`加载会话失败: ${err instanceof Error ? err.message : String(err)}`, 'error');
    }
  }

  async function selectPeer(peer: string): Promise<void> {
    selectedPeer = peer;
    threadOffset = 0;
    renderSidebar();
    await loadThread(peer, true);
  }

  async function reload(): Promise<void> {
    try {
      conversations = await fetchConversations(
        searchInput.value,
        dirSelect.value as DirectionFilter,
      );
      renderSidebar();
      if (selectedPeer) {
        await loadThread(selectedPeer);
      }
    } catch (err) {
      deps.onToast(`加载联系人列表失败: ${err instanceof Error ? err.message : String(err)}`, 'error');
    }
  }

  searchInput.addEventListener('input', () => {
    window.clearTimeout(searchTimer);
    searchTimer = window.setTimeout(() => void reload(), 240);
  });

  dirSelect.addEventListener('change', () => void reload());

  btnBack.addEventListener('click', () => {
    layout.classList.remove('is-thread-open');
  });

  btnFilterInMessages.addEventListener('click', () => {
    if (selectedPeer) {
      deps.onFilterInMessages(selectedPeer);
    }
  });

  threadPageSize.addEventListener('change', () => {
    threadLimit = Number(threadPageSize.value) || 50;
    threadOffset = 0;
    if (selectedPeer) {
      void loadThread(selectedPeer, true);
    }
  });

  btnThreadOlder.addEventListener('click', () => {
    if (!selectedPeer || threadOffset + threadLimit >= threadTotal) return;
    threadOffset += threadLimit;
    void loadThread(selectedPeer, false);
  });

  btnThreadNewer.addEventListener('click', () => {
    if (!selectedPeer || threadOffset <= 0) return;
    threadOffset = Math.max(0, threadOffset - threadLimit);
    void loadThread(selectedPeer, true);
  });

  threadInput.addEventListener('input', updateCharCount);
  threadInput.addEventListener('keydown', (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
      e.preventDefault();
      composerForm.requestSubmit();
    }
  });

  composerForm.addEventListener('submit', async (e) => {
    e.preventDefault();
    if (!selectedPeer) return;
    const content = threadInput.value.trim();
    if (!content) return;

    btnSend.disabled = true;
    btnSend.textContent = '发送中...';
    try {
      await deps.onSendSMS(selectedPeer, content);
      threadInput.value = '';
      updateCharCount();
    } finally {
      btnSend.disabled = false;
      btnSend.textContent = '发送回复';
    }
  });

  updateCharCount();

  return { reload, selectPeer };
}
