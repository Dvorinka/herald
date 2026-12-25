import { iso, newId } from "../data.ts";
import { HttpError, page, readJson, storeFor } from "../shared.ts";
import { createVoiceRoutes } from "../voice.ts";

export const routes = createVoiceRoutes({ storeFor, readJson, HttpError, newId, iso, page });
