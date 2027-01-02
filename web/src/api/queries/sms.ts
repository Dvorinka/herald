import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { useProject } from "@/lib/project";
import { listSmsSenders } from "@/lib/sms";

import { api, scoped, unwrap } from "../client";

export function useSmsSenders() {
  const project = useProject();
  return useQuery({
    queryKey: ["sms-senders", project],
    queryFn: () => listSmsSenders(project),
    staleTime: 10_000,
  });
}

export function useMarkSMSConversationRead() {
  const p = useProject();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (number: string) =>
      unwrap(
        api.POST("/v1/sms/conversations/{number}/read", {
          params: { path: { number }, header: scoped(p) },
        }),
      ),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: [p, "sms-conversations"] });
      void qc.invalidateQueries({ queryKey: [p, "dashboard-bootstrap"] });
    },
  });
}
