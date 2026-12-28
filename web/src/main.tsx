import "./index.css";

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { LazyMotion, MotionConfig, domAnimation } from "motion/react";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { RouterProvider } from "react-router";

import { ApiError } from "@/api/client";
import { Toaster } from "@/components/ui/sonner";
import { TitleTips } from "@/components/ui/tips";
import { TooltipProvider } from "@/components/ui/tooltip";

import { ensureLocaleLoaded, getLocale, useLocale } from "./lib/i18n";
import { router } from "./router";

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 10_000,
      // 4xx are answers, not blips: do not retry them.
      retry: (n, e) => !(e instanceof ApiError && e.status >= 400 && e.status < 500) && n < 2,
    },
  },
});

const rootEl = document.getElementById("root");
if (!rootEl) throw new Error("#root is missing from index.html");
const root = rootEl;

// Subscribing at the root re-renders the router tree on a locale switch,
// so screens whose strings come through lib helpers update too.
function Root() {
  useLocale();
  return (
    <StrictMode>
      <QueryClientProvider client={queryClient}>
        <LazyMotion features={domAnimation} strict>
          <MotionConfig reducedMotion="user">
            <TooltipProvider>
              <RouterProvider router={router} />
              <Toaster />
              <TitleTips />
            </TooltipProvider>
          </MotionConfig>
        </LazyMotion>
      </QueryClientProvider>
    </StrictMode>
  );
}

async function mount() {
  if (getLocale() === "cs") {
    await ensureLocaleLoaded("cs").catch(() => undefined);
  }
  createRoot(root).render(<Root />);
}

void mount();
