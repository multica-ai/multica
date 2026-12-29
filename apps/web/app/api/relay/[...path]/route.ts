import { proxyPosthog } from "@/platform/posthog-proxy";

export const runtime = "nodejs";

type RouteContext = {
  params: Promise<{ path: string[] }>;
};

async function handle(request: Request, context: RouteContext): Promise<Response> {
  const { path } = await context.params;
  return proxyPosthog(request, path);
}

export async function GET(request: Request, context: RouteContext): Promise<Response> {
  return handle(request, context);
}

export async function POST(request: Request, context: RouteContext): Promise<Response> {
  return handle(request, context);
}

export async function HEAD(request: Request, context: RouteContext): Promise<Response> {
  return handle(request, context);
}

export async function OPTIONS(request: Request, context: RouteContext): Promise<Response> {
  return handle(request, context);
}
