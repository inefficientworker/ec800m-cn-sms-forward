import { countSmsSegments, formatFullTime, renderSmsContent } from './text.ts';
import type { SMS } from './types.ts';

/**
 * Fallback for browsers without native <dialog closedby="any"> support (e.g. Safari).
 */
export function installDialogLightDismissFallback(): void {
  if ('closedBy' in HTMLDialogElement.prototype) {
    return;
  }
  const outside = (e: PointerEvent, dialog: HTMLDialogElement): boolean => {
    const r = dialog.getBoundingClientRect();
    return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom;
  };
  document.querySelectorAll<HTMLDialogElement>('dialog[closedby="any"]').forEach((dialog) => {
    let pressedOutside = false;
    dialog.addEventListener('pointerdown', (e) => {
      pressedOutside = outside(e, dialog);
    });
    dialog.addEventListener('pointerup', (e) => {
      if (pressedOutside && outside(e, dialog)) {
        dialog.close();
      }
    });
  });
}

export interface DialogControllers {
  openCompose(prefillPeer?: string): void;
  openDetail(sms: SMS): void;
  confirmDelete(message: string): Promise<boolean>;
}

export interface DialogDeps {
  onSendSMS: (peer: string, content: string) => Promise<void>;
  onDeleteSMS: (ids: number[]) => Promise<void>;
  onCopyText: (text: string, label: string) => Promise<void>;
}

export function initDialogs(deps: DialogDeps): DialogControllers {
  installDialogLightDismissFallback();

  // Generic close buttons
  document.querySelectorAll<HTMLButtonElement>('[data-close-dialog]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const id = btn.dataset.closeDialog;
      if (!id) return;
      const dlg = document.getElementById(id) as HTMLDialogElement | null;
      dlg?.close();
    });
  });

  // Compose Dialog
  const composeDialog = document.getElementById('dialog-compose') as HTMLDialogElement;
  const composeForm = document.getElementById('form-compose') as HTMLFormElement;
  const composePeer = document.getElementById('compose-peer') as HTMLInputElement;
  const composeContent = document.getElementById('compose-content') as HTMLTextAreaElement;
  const composeCharCount = document.getElementById('compose-char-count') as HTMLSpanElement;
  const composeSubmit = document.getElementById('btn-compose-submit') as HTMLButtonElement;

  const updateComposeCount = () => {
    const info = countSmsSegments(composeContent.value);
    composeCharCount.textContent = `${info.chars} 字 · ${info.segments} 条 (${info.encoding})`;
  };
  composeContent.addEventListener('input', updateComposeCount);

  composeForm.addEventListener('submit', async (e) => {
    e.preventDefault();
    const peer = composePeer.value.trim();
    const content = composeContent.value.trim();
    if (!peer || !content) return;

    composeSubmit.disabled = true;
    composeSubmit.textContent = '发送中...';
    try {
      await deps.onSendSMS(peer, content);
      composeForm.reset();
      updateComposeCount();
      composeDialog.close();
    } finally {
      composeSubmit.disabled = false;
      composeSubmit.textContent = '发送';
    }
  });

  // Detail Dialog
  const detailDialog = document.getElementById('dialog-detail') as HTMLDialogElement;
  const detailDir = document.getElementById('detail-dir') as HTMLElement;
  const detailPeer = document.getElementById('detail-peer') as HTMLElement;
  const detailTime = document.getElementById('detail-time') as HTMLElement;
  const detailId = document.getElementById('detail-id') as HTMLElement;
  const detailContent = document.getElementById('detail-content') as HTMLElement;
  const btnDetailCopy = document.getElementById('btn-detail-copy') as HTMLButtonElement;
  const btnDetailReply = document.getElementById('btn-detail-reply') as HTMLButtonElement;
  const btnDetailDelete = document.getElementById('btn-detail-delete') as HTMLButtonElement;

  let currentDetail: SMS | null = null;

  btnDetailCopy.addEventListener('click', () => {
    if (currentDetail) void deps.onCopyText(currentDetail.content, '短信内容');
  });
  btnDetailReply.addEventListener('click', () => {
    const peer = currentDetail?.peer;
    detailDialog.close();
    if (peer) openCompose(peer);
  });
  btnDetailDelete.addEventListener('click', async () => {
    if (!currentDetail) return;
    const id = currentDetail.id;
    detailDialog.close();
    const ok = await confirmDelete(`确定要删除来自 ${currentDetail.peer} 的这条短信 (#${id}) 吗？`);
    if (ok) {
      await deps.onDeleteSMS([id]);
    }
  });

  // Confirm Dialog
  const confirmDialog = document.getElementById('dialog-confirm') as HTMLDialogElement;
  const confirmMessage = document.getElementById('confirm-message') as HTMLElement;

  function confirmDelete(message: string): Promise<boolean> {
    confirmMessage.textContent = message;
    confirmDialog.returnValue = '';
    return new Promise((resolve) => {
      const onClose = () => {
        const result = confirmDialog.returnValue === 'confirm';
        confirmDialog.returnValue = '';
        confirmDialog.removeEventListener('close', onClose);
        resolve(result);
      };
      confirmDialog.addEventListener('close', onClose);
      confirmDialog.showModal();
    });
  }

  function openCompose(prefillPeer?: string): void {
    if (prefillPeer) {
      composePeer.value = prefillPeer;
    }
    updateComposeCount();
    composeDialog.showModal();
    if (prefillPeer) {
      composeContent.focus();
    } else {
      composePeer.focus();
    }
  }

  function openDetail(sms: SMS): void {
    currentDetail = sms;
    detailDir.textContent = sms.direction === 0 ? '收到' : '发出';
    detailPeer.textContent = sms.peer;
    detailTime.textContent = formatFullTime(sms.time);
    detailId.textContent = `#${sms.id}`;
    renderSmsContent(detailContent, sms.content, {
      onCopyNumber: (num) => void deps.onCopyText(num, `数字 ${num}`),
    });
    detailDialog.showModal();
  }

  return { openCompose, openDetail, confirmDelete };
}
