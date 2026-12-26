import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { useProject } from "@/lib/project";

import { api, ApiError, scoped, unwrap, type Schemas } from "../client";

/** The herald_csrf cookie, echoed on session mutations (the members ops declare it as a required header). */
function csrf(): string {
  if (typeof document === "undefined") return "";
  for (const part of document.cookie.split(";")) {
    const [name, ...rest] = part.trim().split("=");
    if (name === "herald_csrf") return decodeURIComponent(rest.join("="));
  }
  return "";
}
// Members and invites are session calls: the project scope rides the typed
// Herald-Project parameter and the CSRF cookie echoes beside it.
export function useMembers() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "members"],
    queryFn: () => unwrap(api.GET("/v1/members", { params: { header: scoped(p) } })),
  });
}

export function useInvites() {
  const p = useProject();
  return useQuery({
    queryKey: [p, "invites"],
    queryFn: () => unwrap(api.GET("/v1/invites", { params: { header: scoped(p) } })),
  });
}

export function useCreateInvite() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["CreateInviteRequest"]) =>
      unwrap(api.POST("/v1/invites", { params: { header: { ...scoped(p), "X-Herald-CSRF": csrf() } }, body })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "invites"] }),
  });
}

export function useUpdateMemberRole() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (arg: { id: string; role: Schemas["Member"]["role"] }) =>
      unwrap(api.PATCH("/v1/members/{userId}", { params: { header: { ...scoped(p), "X-Herald-CSRF": csrf() }, path: { userId: arg.id } }, body: { role: arg.role } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: [p, "members"] });
      void qc.invalidateQueries({ queryKey: ["me"] });
    },
  });
}

export function useRemoveMember() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      const res = await api.DELETE("/v1/members/{userId}", { params: { header: { ...scoped(p), "X-Herald-CSRF": csrf() }, path: { userId: id } } });
      if (res.error !== undefined || !res.response.ok) {
        // SAFETY: a failed DELETE returns the spec's Error body or no body; both shapes are handled below.
        const e = res.error as Schemas["Error"] | undefined;
        throw new ApiError(res.response.status, e?.error?.code ?? `http_${res.response.status}`, e?.error?.message ?? "The request failed.");
      }
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: [p, "members"] });
      void qc.invalidateQueries({ queryKey: ["me"] });
    },
  });
}

export function useRevokeInvite() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      const res = await api.DELETE("/v1/invites/{id}", { params: { header: { ...scoped(p), "X-Herald-CSRF": csrf() }, path: { id } } });
      if (res.error !== undefined || !res.response.ok) {
        // SAFETY: a failed DELETE returns the spec's Error body or no body; both shapes are handled below.
        const e = res.error as Schemas["Error"] | undefined;
        throw new ApiError(res.response.status, e?.error?.code ?? `http_${res.response.status}`, e?.error?.message ?? "The request failed.");
      }
    },
    onSuccess: () => void qc.invalidateQueries({ queryKey: [p, "invites"] }),
  });
}

/**
 * Accepting an invite needs no project scope: the token is the credential,
 * and the project is the invite's. A signed-in caller still echoes the
 * CSRF cookie; without a session the header is empty and the server
 * ignores it. The spec declares no CSRF parameter on this op, so the
 * header rides the request init like Herald-Project does above.
 */
export function useAcceptInvite() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["AcceptInviteRequest"]) =>
      unwrap(api.POST("/v1/invites/accept", { headers: { "X-Herald-CSRF": csrf() }, body })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["me"] }),
  });
}
