import { useQueryClient } from "@tanstack/vue-query";
import { useApiClient, unwrap, ApiError } from "@/lib/apiClient";
import { useApi } from "@/composables/useApi";
import type { components } from "@/types/api";

export type SupplierInvoice = components["schemas"]["SupplierInvoice"];
export type Supplier = components["schemas"]["Supplier"];
export type SupplierInvoiceInput =
  components["schemas"]["SupplierInvoiceInput"];
export type SupplierInvoiceProposal =
  components["schemas"]["SupplierInvoiceProposal"];
export type SupplierInvoiceUploadResult =
  components["schemas"]["SupplierInvoiceUploadResult"];
export type SupplierInvoiceConfirmOutcome =
  components["schemas"]["SupplierInvoiceConfirmOutcome"];
export type SupplierInvoiceStatus = SupplierInvoice["status"];

const BASE = "/api/v1/admin/accounting";

/** The server's per-request upload limits (handlers/supplier_invoices.go). */
export const MAX_FILES_PER_REQUEST = 20;
export const MAX_BYTES_PER_REQUEST = 60 * 1024 * 1024;
export const MAX_PDF_BYTES = 10 * 1024 * 1024;

/** The refusal codes the SPA words under admin.supplierInvoices.errors. */
export const SUPPLIER_INVOICE_ERROR_CODES = [
  "not_found",
  "supplier_not_found",
  "invalid_name",
  "name_taken",
  "invalid_account",
  "invalid_number",
  "invalid_date",
  "invalid_amount",
  "invalid_kid",
  "invalid_kwh",
  "invalid_period",
  "duplicate_number",
  "duplicate_pdf",
  "invoice_booked",
  "invoice_counted",
  "supplier_has_invoices",
  "invoice_incomplete",
  "reference_period",
  "supplier_account_missing",
  "bank_row_not_candidate",
  "bank_row_taken",
  "booking_refused",
  "voucher_unavailable",
  "file_too_large",
  "not_pdf",
  "unreadable",
  "upload_failed",
  "too_many_files",
  "upload_too_large",
] as const;

/** The locale key for a refusal code (or an error carrying one). */
export function supplierInvoiceErrorKey(e: unknown): string {
  const code =
    typeof e === "string" ? e : e instanceof ApiError ? e.code : undefined;
  return code &&
    (SUPPLIER_INVOICE_ERROR_CODES as readonly string[]).includes(code)
    ? `admin.supplierInvoices.errors.${code}`
    : "admin.supplierInvoices.errors.generic";
}

/**
 * Splits files into upload requests the server takes: at most
 * MAX_FILES_PER_REQUEST files and MAX_BYTES_PER_REQUEST bytes each. A file
 * over MAX_PDF_BYTES still goes, alone in its batch, so the server reports
 * it per file.
 */
export function uploadBatches(
  files: File[],
  maxFiles = 10,
  maxBytes = 40 * 1024 * 1024,
): File[][] {
  const out: File[][] = [];
  let cur: File[] = [];
  let size = 0;
  for (const f of files) {
    if (cur.length && (cur.length >= maxFiles || size + f.size > maxBytes)) {
      out.push(cur);
      cur = [];
      size = 0;
    }
    cur.push(f);
    size += f.size;
  }
  if (cur.length) out.push(cur);
  return out;
}

/**
 * Supplier invoices (BRY-730, BRY-731). Every write is behind the
 * accounting moneyGate, so the caller asks for the step-up
 * (ensureFreshTotp) on the click; the clients re-prompt and replay if the
 * window lapses in between.
 */
export function useSupplierInvoices() {
  const client = useApiClient();
  const { fetchApi } = useApi();
  const qc = useQueryClient();
  // A booking changes Tildel and the books.
  const refresh = () => qc.invalidateQueries({ queryKey: ["accounting"] });
  const invoicePath = (invoiceID: string) => ({
    params: { path: { invoiceID } },
  });
  const supplierPath = (supplierID: string) => ({
    params: { path: { supplierID } },
  });

  return {
    refresh,
    list: async (status?: SupplierInvoiceStatus) =>
      unwrap(
        await client.GET("/api/v1/admin/accounting/supplier-invoices", {
          params: { query: status ? { status } : {} },
        }),
      ).items,
    /**
     * Uploads one batch. The body is multipart, which the typed client does
     * not build, so this one call goes through fetchApi (same TOTP replay).
     */
    upload: async (files: File[]) => {
      const fd = new FormData();
      for (const f of files) fd.append("files", f, f.name);
      const res = await fetchApi<{ results: SupplierInvoiceUploadResult[] }>(
        `${BASE}/supplier-invoices/upload`,
        {
          method: "POST",
          body: fd,
        },
      );
      return res.results;
    },
    update: async (invoiceID: string, body: SupplierInvoiceInput) =>
      unwrap(
        await client.PUT(
          "/api/v1/admin/accounting/supplier-invoices/{invoiceID}",
          { ...invoicePath(invoiceID), body },
        ),
      ),
    remove: async (invoiceID: string) =>
      unwrap(
        await client.DELETE(
          "/api/v1/admin/accounting/supplier-invoices/{invoiceID}",
          invoicePath(invoiceID),
        ),
      ),
    pdfUrl: async (invoiceID: string) =>
      unwrap(
        await client.GET(
          "/api/v1/admin/accounting/supplier-invoices/{invoiceID}/pdf",
          invoicePath(invoiceID),
        ),
      ).url,
    matches: async () =>
      unwrap(
        await client.GET("/api/v1/admin/accounting/supplier-invoices/matches"),
      ).items,
    confirm: async (items: { invoice_id: string; bank_row_id: string }[]) => {
      const res = unwrap(
        await client.POST(
          "/api/v1/admin/accounting/supplier-invoices/confirm",
          { body: { items } },
        ),
      ).results;
      await refresh();
      return res;
    },
    suppliers: async () =>
      unwrap(await client.GET("/api/v1/admin/accounting/suppliers")).items,
    createSupplier: async (body: { name: string; account_code: string }) =>
      unwrap(await client.POST("/api/v1/admin/accounting/suppliers", { body })),
    updateSupplier: async (
      supplierID: string,
      body: { name: string; account_code: string },
    ) =>
      unwrap(
        await client.PUT("/api/v1/admin/accounting/suppliers/{supplierID}", {
          ...supplierPath(supplierID),
          body,
        }),
      ),
    removeSupplier: async (supplierID: string) =>
      unwrap(
        await client.DELETE(
          "/api/v1/admin/accounting/suppliers/{supplierID}",
          supplierPath(supplierID),
        ),
      ),
  };
}
