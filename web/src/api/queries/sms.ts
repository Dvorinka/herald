import { useQuery } from "@tanstack/react-query";

import { useProject } from "@/lib/project";
import { getSmsSenderMonitoring, listSmsSenders, type SnsMonitoring } from "@/lib/sms";

export function useSmsSenders() {
  const project = useProject();
  return useQuery({
    queryKey: ["sms-senders", project],
    queryFn: () => listSmsSenders(project),
    staleTime: 10_000,
  });
}

/** Live AWS SNS spend/CloudWatch snapshot for one SNS sender. */
export function useSmsSenderMonitoring(senderId: string, enabled = true) {
  const project = useProject();
  return useQuery<SnsMonitoring>({
    queryKey: ["sms-monitoring", project, senderId],
    enabled: enabled && senderId !== "",
    queryFn: () => getSmsSenderMonitoring(project, senderId),
    staleTime: 30_000,
    refetchInterval: 60_000,
    retry: false,
  });
}
