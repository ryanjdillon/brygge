import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useQueryClient } from '@tanstack/vue-query'
import { useApiClient, unwrap } from '@/lib/apiClient'
import { useConfirm } from '@/stores/confirm'
import { useFreshTotp } from '@/composables/useFreshTotp'
import { useToast } from '@/composables/useToast'
import { formatNOK, formatDate } from '@/lib/format'
import type { components } from '@/types/api'

export type BankUndoPreview = components['schemas']['BankUndoPreview']

// «Angre bilag» (BRY-735): undo a booked bank row's bilag. The flow is
// fresh TOTP at click time, then the server's dry run, then a confirm that
// names every bilag, row, faktura and supplier invoice the undo touches (or
// the refusal), then the undo. Reusable wherever a bank-linked bilag shows.
export function useBankRowUndo() {
  const { t } = useI18n()
  const client = useApiClient()
  const qc = useQueryClient()
  const askConfirm = useConfirm()
  const { ensureFreshTotp } = useFreshTotp()
  const toast = useToast()
  const busy = ref(false)

  function details(p: BankUndoPreview): string[] {
    const out: string[] = []
    for (const e of p.entries ?? []) {
      const key = e.status === 'draft' ? 'deleteDraft' : e.status === 'voided' ? 'alreadyVoided' : 'reverse'
      out.push(t(`admin.accounting.bankUndo.${key}`, { number: e.entry_number, amount: formatNOK(e.amount), date: formatDate(e.entry_date) }))
    }
    for (const r of p.rows ?? []) {
      out.push(t(r.dismissed ? 'admin.accounting.bankUndo.rowRefund' : 'admin.accounting.bankUndo.rowBack', {
        date: formatDate(r.row_date),
        amount: formatNOK(r.amount),
        text: r.description,
      }))
    }
    for (const f of p.fakturas ?? []) {
      out.push(t('admin.accounting.bankUndo.faktura', { number: f.invoice_number }))
    }
    for (const s of p.supplier_invoices ?? []) {
      out.push(t('admin.accounting.bankUndo.supplierInvoice', {
        supplier: s.supplier || t('admin.accounting.bankUndo.unknownSupplier'),
        number: s.invoice_number,
      }))
    }
    if (p.vipps_rows > 0) out.push(t('admin.accounting.bankUndo.vippsRows', { n: p.vipps_rows }))
    if (p.stripe_payout) out.push(t('admin.accounting.bankUndo.stripePayout'))
    return out
  }

  // Returns true when the bilag was undone.
  async function undo(bankRowId: string, entryNumber: number): Promise<boolean> {
    if (busy.value) return false
    if (!(await ensureFreshTotp())) return false
    busy.value = true
    try {
      const preview = unwrap(
        await client.GET('/api/v1/admin/accounting/bank-rows/{rowID}/unassign-preview', {
          params: { path: { rowID: bankRowId } },
        }),
      )
      if (preview.refusal) {
        await askConfirm({
          title: t('admin.accounting.bankUndo.refusedTitle', { number: entryNumber }),
          body: preview.refusal,
          confirmLabel: t('common.ok'),
          tone: 'info',
        })
        return false
      }
      const ok = await askConfirm({
        title: t('admin.accounting.bankUndo.title', { number: entryNumber }),
        body: t('admin.accounting.bankUndo.body'),
        details: details(preview),
        confirmLabel: t('admin.accounting.bankUndo.confirm'),
        cancelLabel: t('common.cancel'),
        tone: 'danger',
      })
      if (!ok) return false
      unwrap(
        await client.POST('/api/v1/admin/accounting/bank-rows/{rowID}/unassign', {
          params: { path: { rowID: bankRowId } },
          body: { confirm: true },
        }),
      )
      toast.success(t('admin.accounting.bankUndo.done', { number: entryNumber }))
      return true
    } catch (e) {
      toast.error(`${t('common.error')}: ${(e as Error).message}`, 10000)
      return false
    } finally {
      busy.value = false
      void qc.invalidateQueries({ queryKey: ['accounting'] })
      void qc.invalidateQueries({ queryKey: ['bank-rows'] })
    }
  }

  return { undo, busy, details }
}
