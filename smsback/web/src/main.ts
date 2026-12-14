import { deleteSMSBatch, fetchStats, sendSMS } from './api.ts';
import { initConversationsView } from './conversationsView.ts';
import { initDialogs } from './dialogs.ts';
import { initMessagesView } from './messagesView.ts';
import { formatFullTime } from './text.ts';
import { initThemeToggle } from './theme.ts';
import type {
  DeviceStatus,
  SMSCreatedEvent,
  SMSDeletedEvent,
  SendResultEvent,
  StatsData,
} from './types.ts';

function showToast(message: string, kind: 'success' | 'error' | 'info' = 'info'): void {
  const container = document.getElementById('toast-container');
  if (!container) return;
  const el = document.createElement('div');
  el.className = `toast is-${kind}`;
  el.textContent = message;
  container.appendChild(el);
  window.setTimeout(() => {
    el.remove();
  }, 4200);
}

function legacyCopy(text: string): boolean {
  const previousFocus = document.activeElement as HTMLElement | null;
  const field = Object.assign(document.createElement('textarea'), { value: text });
  field.setAttribute('readonly', '');
  field.style.cssText = 'position:fixed;inset-block-start:0;opacity:0';
  document.body.append(field);
  field.select();
  try {
    return document.execCommand('copy');
  } finally {
    field.remove();
    previousFocus?.focus({ preventScroll: true });
  }
}

async function copyText(text: string, label: string): Promise<void> {
  if (!navigator.clipboard?.writeText) {
    if (legacyCopy(text)) {
      showToast(`已复制${label}`, 'success');
    } else {
      showToast('复制失败，请检查浏览器剪贴板权限', 'error');
    }
    return;
  }
  try {
    await navigator.clipboard.writeText(text);
    showToast(`已复制${label}`, 'success');
  } catch {
    if (legacyCopy(text)) {
      showToast(`已复制${label}`, 'success');
    } else {
      showToast('复制失败，请检查浏览器剪贴板权限', 'error');
    }
  }
}

function updateDeviceStatus(status: DeviceStatus): void {
  const pill = document.getElementById('device-status');
  const text = document.getElementById('device-status-text');
  if (!pill || !text) return;

  pill.classList.toggle('is-online', status.online);
  pill.classList.toggle('is-offline', !status.online);

  if (status.online) {
    const names = status.clients.length > 0 ? status.clients.join(', ') : 'EC800M';
    text.textContent = `设备在线 (${status.clients.length})`;
    pill.title = `已连接客户端: ${names}\n最近活跃: ${formatFullTime(status.last_seen)}`;
  } else {
    text.textContent = '设备离线';
    pill.title = status.last_seen
      ? `离线 · 上次活跃: ${formatFullTime(status.last_seen)}`
      : '等待 EC800M MQTT 连接';
  }
}

function updateStatsUI(stats: StatsData): void {
  const set = (id: string, val: number) => {
    const el = document.getElementById(id);
    if (el) el.textContent = String(val);
  };
  set('stat-total', stats.total);
  set('stat-received', stats.received);
  set('stat-sent', stats.sent);
  set('stat-peers', stats.peers);
}

function main(): void {
  const btnTheme = document.getElementById('btn-theme') as HTMLButtonElement;
  initThemeToggle(btnTheme);

  const tabMessages = document.getElementById('tab-messages') as HTMLButtonElement;
  const tabConversations = document.getElementById('tab-conversations') as HTMLButtonElement;
  const viewMessages = document.getElementById('view-messages') as HTMLElement;
  const viewConversations = document.getElementById('view-conversations') as HTMLElement;
  const btnCompose = document.getElementById('btn-compose') as HTMLButtonElement;

  let activeTab: 'messages' | 'conversations' = 'messages';
  const pendingSendReqs = new Map<number, string>(); // req_id -> peer

  async function refreshStats(): Promise<void> {
    try {
      const res = await fetchStats();
      updateStatsUI(res.stats);
      updateDeviceStatus(res.device);
    } catch {
      // ignore transient errors
    }
  }

  async function handleSendSMS(peer: string, content: string): Promise<void> {
    try {
      const res = await sendSMS(peer, content);
      pendingSendReqs.set(res.req_id, peer);
      showToast(`已下发至设备发送 (${peer})，等待执行回执...`, 'info');
    } catch (err) {
      showToast(`发信失败: ${err instanceof Error ? err.message : String(err)}`, 'error');
      throw err;
    }
  }

  async function refreshAll(): Promise<void> {
    await Promise.all([
      refreshStats(),
      messagesView.reload(),
      conversationsView.reload(),
    ]);
  }

  async function handleDeleteWithConfirm(ids: number[], promptText: string): Promise<void> {
    const confirmed = await dialogs.confirmDelete(promptText);
    if (!confirmed) return;
    try {
      const res = await deleteSMSBatch(ids);
      showToast(`已删除 ${res.deleted} 条短信`, 'success');
      await refreshAll();
    } catch (err) {
      showToast(`删除失败: ${err instanceof Error ? err.message : String(err)}`, 'error');
    }
  }

  const dialogs = initDialogs({
    onSendSMS: handleSendSMS,
    onDeleteSMS: async (ids) => {
      try {
        const res = await deleteSMSBatch(ids);
        showToast(`已删除 ${res.deleted} 条短信`, 'success');
        await refreshAll();
      } catch (err) {
        showToast(`删除失败: ${err instanceof Error ? err.message : String(err)}`, 'error');
      }
    },
    onCopyText: copyText,
  });

  function switchTab(next: 'messages' | 'conversations'): void {
    activeTab = next;
    const isMsg = next === 'messages';
    tabMessages.classList.toggle('is-active', isMsg);
    tabMessages.setAttribute('aria-selected', String(isMsg));
    tabConversations.classList.toggle('is-active', !isMsg);
    tabConversations.setAttribute('aria-selected', String(!isMsg));
    viewMessages.hidden = !isMsg;
    viewConversations.hidden = isMsg;
    if (!isMsg) {
      void conversationsView.reload();
    }
  }

  const messagesView = initMessagesView({
    onOpenDetail: (sms) => dialogs.openDetail(sms),
    onReplyPeer: (peer) => dialogs.openCompose(peer),
    onOpenConversation: (peer) => {
      switchTab('conversations');
      void conversationsView.selectPeer(peer);
    },
    onDeleteBatch: handleDeleteWithConfirm,
    onCopyText: copyText,
    onToast: showToast,
  });

  const conversationsView = initConversationsView({
    onSendSMS: handleSendSMS,
    onDeleteBatch: handleDeleteWithConfirm,
    onFilterInMessages: (peer) => {
      switchTab('messages');
      messagesView.filterByPeer(peer);
    },
    onCopyText: copyText,
    onToast: showToast,
  });

  tabMessages.addEventListener('click', () => switchTab('messages'));
  tabConversations.addEventListener('click', () => switchTab('conversations'));
  btnCompose.addEventListener('click', () => dialogs.openCompose());

  // Global keyboard shortcuts
  document.addEventListener('keydown', (e) => {
    const target = e.target as HTMLElement | null;
    const isTyping =
      target !== null &&
      (target.tagName === 'INPUT' ||
        target.tagName === 'TEXTAREA' ||
        target.tagName === 'SELECT' ||
        target.isContentEditable);
    if (isTyping || e.ctrlKey || e.metaKey || e.altKey) {
      return;
    }
    if (e.key === '/') {
      e.preventDefault();
      if (activeTab !== 'messages') switchTab('messages');
      messagesView.focusSearch();
    } else if (e.key === 'n' || e.key === 'N') {
      e.preventDefault();
      dialogs.openCompose();
    } else if (e.key === '1') {
      switchTab('messages');
    } else if (e.key === '2') {
      switchTab('conversations');
    }
  });

  // Real-time Server-Sent Events
  function connectSSE(): void {
    const es = new EventSource('/api/events');

    es.addEventListener('device_status', (ev) => {
      try {
        const status = JSON.parse((ev as MessageEvent<string>).data) as DeviceStatus;
        updateDeviceStatus(status);
      } catch {
        // ignore malformed frame
      }
    });

    es.addEventListener('sms_created', (ev) => {
      try {
        const data = JSON.parse((ev as MessageEvent<string>).data) as SMSCreatedEvent;
        if (data.sms.direction === 0) {
          showToast(`收到新短信 (${data.sms.peer}): ${data.sms.content.slice(0, 40)}`, 'info');
        } else {
          pendingSendReqs.delete(data.req_id);
          showToast(`短信发送成功 (${data.sms.peer})`, 'success');
        }
        void refreshAll();
      } catch {
        // ignore
      }
    });

    es.addEventListener('send_result', (ev) => {
      try {
        const res = JSON.parse((ev as MessageEvent<string>).data) as SendResultEvent;
        const peer = pendingSendReqs.get(res.req_id);
        pendingSendReqs.delete(res.req_id);
        if (!res.ok) {
          showToast(
            `发信失败${peer ? ` (${peer})` : ''}: ${res.error ?? '未知错误'}`,
            'error',
          );
        }
      } catch {
        // ignore
      }
    });

    es.addEventListener('sms_deleted', (ev) => {
      try {
        JSON.parse((ev as MessageEvent<string>).data) as SMSDeletedEvent;
        void refreshAll();
      } catch {
        // ignore
      }
    });
  }

  connectSSE();
  void refreshAll();
}

document.addEventListener('DOMContentLoaded', main);
