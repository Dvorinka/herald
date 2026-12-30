import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { api, ApiError, csrfToken, unwrap, type Schemas } from "../client";

import { isAuthError } from "./shared";

export function useMe() {
  // No retries: a 401 here gates the whole app to login/bootstrap, and the
  // router must learn that now, not after the retry backoff.
  return useQuery({ queryKey: ["me"], queryFn: () => unwrap(api.GET("/v1/me")), staleTime: 60_000, retry: false });
}

export function useLogin() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Schemas["LoginRequest"]) => unwrap(api.POST("/v1/auth/login", { body })),
    onSuccess: (data) => qc.setQueryData(["me"], data),
  });
}

export function useBootstrap() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ name, email, password, adminKey, bootstrapToken }: { name: string; email: string; password: string; adminKey?: string; bootstrapToken?: string }) =>
      unwrap(
        api.POST("/v1/auth/bootstrap", {
          body: { name, email, password },
          // The contract carries the upgrade-guard admin key as a Bearer header.
          ...(adminKey ? { headers: { Authorization: `Bearer ${adminKey}` } } : {}),
          ...(bootstrapToken ? { params: { header: { "X-Herald-Bootstrap-Token": bootstrapToken } } } : {}),
        }),
      ),
    onSuccess: (data) => qc.setQueryData(["me"], data),
  });
}

/** Public SSO availability for the login page; no retries, the button simply stays hidden until this answers enabled. */
export function useOIDCConfig() {
  return useQuery({ queryKey: ["oidc-config"], queryFn: () => unwrap(api.GET("/v1/auth/oidc/config")), staleTime: 300_000, retry: false });
}

export function useLogout() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async () => {
      const { error, response } = await api.POST("/v1/auth/logout", {
        params: { header: { "X-Herald-CSRF": csrfToken() ?? "" } },
      });
      if (!response.ok) {
        const e = isAuthError(error);
        throw new ApiError(response.status, e?.code ?? `http_${response.status}`, e?.message ?? "Sign out failed. Try again.");
      }
      if (typeof window !== "undefined") {
        window.sessionStorage.removeItem("herald.playground.key");
      }
      qc.clear();
    },
  });
}

export function useTotpEnroll() {
  return useMutation({
    mutationFn: () => unwrap(api.POST("/v1/me/totp", { params: { header: { "X-Herald-CSRF": csrfToken() ?? "" } } })),
  });
}

export function useTotpConfirm() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (code: string) =>
      unwrap(api.POST("/v1/me/totp/confirm", { params: { header: { "X-Herald-CSRF": csrfToken() ?? "" } }, body: { code } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["me"] }),
  });
}

export function useTotpRecoveryCodes() {
  return useMutation({
    mutationFn: (code: string) =>
      unwrap(api.POST("/v1/me/totp/recovery-codes", { params: { header: { "X-Herald-CSRF": csrfToken() ?? "" } }, body: { code } })),
  });
}

export function useTotpDisable() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (code: string) => {
      const { error, response } = await api.DELETE("/v1/me/totp", {
        params: { header: { "X-Herald-CSRF": csrfToken() ?? "" } },
        body: { code },
      });
      if (!response.ok) {
        const e = isAuthError(error);
        throw new ApiError(response.status, e?.code ?? `http_${response.status}`, e?.message ?? "Could not turn off authenticator sign-in.");
      }
      await qc.invalidateQueries({ queryKey: ["me"] });
    },
  });
}

export function useMySessions() {
  return useQuery({
    queryKey: ["me-sessions"],
    queryFn: () => unwrap(api.GET("/v1/me/sessions")),
    staleTime: 60_000,
    retry: false,
  });
}

export function useRevokeSession() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (sessionId: string) => {
      const { error, response } = await api.DELETE("/v1/me/sessions/{sessionId}", {
        params: { path: { sessionId }, header: { "X-Herald-CSRF": csrfToken() ?? "" } },
      });
      if (!response.ok) {
        const e = isAuthError(error);
        throw new ApiError(response.status, e?.code ?? `http_${response.status}`, e?.message ?? "Could not revoke that session.");
      }
      await qc.invalidateQueries({ queryKey: ["me-sessions"] });
    },
  });
}

export function useRevokeOtherSessions() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => unwrap(api.POST("/v1/me/sessions/revoke-others", { params: { header: { "X-Herald-CSRF": csrfToken() ?? "" } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["me-sessions"] }),
  });
}

export function useChangePassword() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (body: Schemas["PasswordChangeRequest"]) => {
      const { error, response } = await api.PUT("/v1/me/password", {
        params: { header: { "X-Herald-CSRF": csrfToken() ?? "" } },
        body,
      });
      if (!response.ok) {
        const e = isAuthError(error);
        throw new ApiError(response.status, e?.code ?? `http_${response.status}`, e?.message ?? "Could not change your password.");
      }
      await qc.invalidateQueries({ queryKey: ["me-sessions"] });
    },
  });
}
