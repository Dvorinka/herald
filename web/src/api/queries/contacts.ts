import { keepPreviousData, useInfiniteQuery, useMutation, useQueryClient } from "@tanstack/react-query";

import { useProject } from "@/lib/project";

import { api, scoped, unwrap, type Schemas } from "../client";

import { LIVE } from "./shared";

export function useContacts(q: string) {
  const p = useProject();
  return useInfiniteQuery({
    queryKey: [p, "contacts", q],
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET("/v1/contacts", {
          params: { header: scoped(p), query: { limit: 50, cursor: pageParam, q: q || undefined } },
        }),
      ),
    // SAFETY: widens the literal undefined to the cursor type; the first page has no cursor.
    initialPageParam: undefined as string | undefined,
    // SAFETY: the JSON page shape; the csv shape is only requested by useExportContacts.
    getNextPageParam: (last) => (last as Schemas["ContactList"]).next_cursor ?? undefined,
    placeholderData: keepPreviousData,
    refetchInterval: LIVE,
  });
}

/** One contact's unified timeline: its own events merged with the emails sent to its address, newest first */
export function useContactTimeline(contactId: string) {
  const p = useProject();
  return useInfiniteQuery({
    queryKey: [p, "contact-timeline", contactId],
    enabled: contactId !== "",
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET("/v1/contacts/{id}/timeline", {
          params: { header: scoped(p), path: { id: contactId }, query: { limit: 50, cursor: pageParam } },
        }),
      ),
    // SAFETY: widens the literal undefined to the cursor type; the first page has no cursor.
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    placeholderData: keepPreviousData,
  });
}

export function useCreateContact() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateContactRequest"]) =>
      unwrap(api.POST("/v1/contacts", { params: { header: scoped(p) }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "contacts"] }),
  });
}

export function useUpdateContact() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (arg: { id: string; body: Schemas["UpdateContactRequest"] }) =>
      unwrap(api.PATCH("/v1/contacts/{id}", { params: { header: scoped(p), path: { id: arg.id } }, body: arg.body })),
    onSuccess: (_data, arg) => {
      void qc.invalidateQueries({ queryKey: [p, "contacts"] });
      void qc.invalidateQueries({ queryKey: [p, "events", arg.id] });
    },
  });
}

export function useDeleteContact() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      unwrap(api.DELETE("/v1/contacts/{id}", { params: { header: scoped(p), path: { id } } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "contacts"] }),
  });
}

/** Import by posting the CSV text itself; the server counts created, existing and invalid rows. */
export function useImportContactsCsv() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (csv: string) =>
      unwrap(
        api.POST("/v1/contacts/import", {
          params: { header: scoped(p) },
          body: csv,
          headers: { "Content-Type": "text/csv" },
          // The default serializer JSON-stringifies every body; the CSV text goes as-is.
          bodySerializer: (body) => body,
        }),
      ),
    onSuccess: () => qc.invalidateQueries({ queryKey: [p, "contacts"] }),
  });
}

/** Every contact matching `q` as CSV text, for the Export download. */
export function useExportContacts() {
  const p = useProject();
  return useMutation({
    mutationFn: (q: string) =>
      unwrap(
        api.GET("/v1/contacts", {
          params: { header: scoped(p), query: { format: "csv", q: q || undefined } },
          parseAs: "text",
        }),
      ),
  });
}
