// REST helper for gateway endpoints.
// Authentication travels in the HttpOnly session cookie; no tenant header is
// trusted by the browser client.

export function gatewayHttpBase(): string {
  if (typeof window !== "undefined") {
    return "/api/v1";
  }
  return process.env.NEXT_PUBLIC_GATEWAY_HTTP || "http://localhost:3001/api/v1";
}

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(`${gatewayHttpBase()}${path}`, {
    method,
    credentials: "include",
    headers: {
      "Content-Type": "application/json",
    },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  // Read the body exactly once; Response streams cannot be consumed twice.
  if (res.status === 204) return undefined as T;
  const text = await res.text();
  let payload: unknown;
  if (text) {
    try {
      payload = JSON.parse(text);
    } catch {
      if (!res.ok) {
        throw new Error(text.trim().slice(0, 300) || `HTTP ${res.status}`);
      }
      throw new Error(`Unexpected non-JSON response (HTTP ${res.status})`);
    }
  }
  if (!res.ok) {
    const err = payload as { error?: string; message?: string } | undefined;
    throw new Error(err?.error || err?.message || `HTTP ${res.status}`);
  }
  return payload as T;
}

export const apiGet = <T,>(path: string) => request<T>("GET", path);
export const apiPost = <T,>(path: string, body?: unknown) => request<T>("POST", path, body);
export const apiPatch = <T,>(path: string, body?: unknown) => request<T>("PATCH", path, body);
export const apiDelete = <T,>(path: string) => request<T>("DELETE", path);

export function exportUrl(path: string): string {
  return `${gatewayHttpBase()}${path}`;
}
