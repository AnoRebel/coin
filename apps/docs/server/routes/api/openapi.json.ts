// Serves the committed OpenAPI document so the Scalar page, and anyone
// browsing the site, reads the same file the node embeds.
import spec from "../../../../../spec/openapi/openapi.json";

export default defineEventHandler(() => spec);
