import { useQuery } from "@tanstack/react-query";

import { useProject } from "@/lib/project";
import { listSmsSenders } from "@/lib/sms";

export function useSmsSenders() {
  const project = useProject();
  return useQuery({
    queryKey: ["sms-senders", project],
    queryFn: () => listSmsSenders(project),
    staleTime: 10_000,
  });
}
