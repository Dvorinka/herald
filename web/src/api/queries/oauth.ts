import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { api, ApiError, csrfToken, unwrap } from "../client";
import { isAuthError } from "./shared";

export interface OAuthClientInfo {
  client_id: string;
  client_name: string;
  redirect_uris: string[];
  grant_types: string[];
  token_endpoint_auth_method: string;
  created_at: string;
}

export interface OAuthGrantItem {
  id: string;
  client_id: string;
  client_name: string;
  project_id: string;
  project_slug: string;
  project_name: string;
  scopes: string[];
  expires_at: string;
  last_used_at?: string | null;
  created_at: string;
}

export function useOAuthClient(clientId: string) {
  return useQuery({
    queryKey: ["oauth-client", clientId],
    enabled: clientId !== "",
    retry: false,
    queryFn: () =>
      unwrap(
        api.GET("/v1/oauth/clients/{clientId}", {
          params: { path: { clientId } },
        }),
      ),
  });
}

export function useApproveOAuth() {
  return useMutation({
    mutationFn: (body: {
      client_id: string;
      redirect_uri: string;
      project_slug: string;
      scopes: string[];
      code_challenge: string;
      code_challenge_method: "S256";
      state?: string;
    }) =>
      unwrap(
        api.POST("/v1/oauth/approve", {
          params: { header: { "X-Herald-CSRF": csrfToken() ?? "" } },
          body,
        }),
      ),
  });
}

export function useOAuthGrants() {
  return useQuery({
    queryKey: ["oauth-grants"],
    staleTime: 30_000,
    retry: false,
    queryFn: () => unwrap(api.GET("/v1/oauth/grants")),
  });
}

export function useRevokeOAuthGrant() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      const { error, response } = await api.DELETE("/v1/oauth/grants/{id}", {
        params: { path: { id }, header: { "X-Herald-CSRF": csrfToken() ?? "" } },
      });
      if (!response.ok) {
        const e = isAuthError(error);
        throw new ApiError(response.status, e?.code ?? `http_${response.status}`, e?.message ?? "Could not revoke that grant.");
      }
    },
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["oauth-grants"] }),
  });
}
