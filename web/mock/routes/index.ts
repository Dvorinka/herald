// Ordered route registry for the dev/e2e mock. Each module exports a chunk
// of the mock's match table; the concatenation order is the route precedence.
// New channel modules (voice) slot in before the catch-all fallback.
import { routes as authRoutes } from "./auth.ts";
import { routes as oauthRoutes } from "./oauth.ts";
import { routes as systemRoutes } from "./system.ts";
import { routes as costsRoutes } from "./costs.ts";
import { routes as emailsRoutes } from "./emails.ts";
import { routes as eventsRoutes } from "./events.ts";
import { routes as settingsRoutes } from "./settings.ts";
import { routes as organizationsRoutes } from "./organizations.ts";
import { routes as inboundRoutes } from "./inbound.ts";
import { routes as domainsRoutes } from "./domains.ts";
import { routes as smsRoutes } from "./sms.ts";
import { routes as pushRoutes } from "./push.ts";
import { routes as smsGatewayRoutes } from "./sms-gateway.ts";
import { routes as providersRoutes } from "./providers.ts";
import { routes as inboundRouteRoutes } from "./inbound-routes.ts";
import { routes as templatesRoutes } from "./templates.ts";
import { routes as apiKeysRoutes } from "./api-keys.ts";
import { routes as suppressionsRoutes } from "./suppressions.ts";
import { routes as contactsRoutes } from "./contacts.ts";
import { routes as webhooksRoutes } from "./webhooks.ts";
import { routes as audienceRoutes } from "./audience.ts";
import { routes as projectsRoutes } from "./projects.ts";
import { routes as verificationsRoutes } from "./verifications.ts";
import { routes as voiceRoutes } from "./voice.ts";

import type { Route } from "../shared.ts";

export const routes: Route[] = [
  ...authRoutes,
  ...oauthRoutes,
  ...systemRoutes,
  ...costsRoutes,
  ...emailsRoutes,
  ...eventsRoutes,
  ...settingsRoutes,
  ...organizationsRoutes,
  ...inboundRoutes,
  ...domainsRoutes,
  ...smsRoutes,
  ...pushRoutes,
  ...smsGatewayRoutes,
  ...providersRoutes,
  ...inboundRouteRoutes,
  ...templatesRoutes,
  ...apiKeysRoutes,
  ...suppressionsRoutes,
  ...contactsRoutes,
  ...webhooksRoutes,
  ...audienceRoutes,
  ...projectsRoutes,
  ...verificationsRoutes,
  ...voiceRoutes,
];
