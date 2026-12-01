import { platformIdentityApi } from './httpClients';

export interface HealthCheck {
  url: string;
  up: boolean;
  status_code: number;
  latency_ms: number;
  error: string;
  checked_at: string;
}

export interface ProductOverview {
  product_id: string;
  name: string;
  site_url: string;
  health_url: string;
  auto_subscribe_existing: boolean;
  stats: {
    total_subscribers: number;
    active_subscribers: number;
    renewed_subscribers: number;
    new_subscribers_7d: number;
    new_subscribers_30d: number;
    events_24h: number;
    unique_users_24h: number;
    unique_users_7d: number;
    unique_users_30d: number;
    last_activity_at: string | null;
  };
  daily: { day: string; events: number; unique_users: number }[];
  uptime_24h: number | null;
  uptime_7d: number | null;
  last_health: HealthCheck | null;
}

export interface ProductActivity {
  id: number;
  user_id: string;
  name: string;
  username: string;
  event: string;
  ip_address: string;
  user_agent: string;
  created_at: string;
}

export async function getProductOverview(productId: string): Promise<ProductOverview> {
  return (await platformIdentityApi.get<ProductOverview>(`/products/${productId}/monitor`)).data;
}

export async function getProductActivity(productId: string, limit = 100): Promise<ProductActivity[]> {
  return (await platformIdentityApi.get<ProductActivity[]>(`/products/${productId}/monitor/activity`, { params: { limit } })).data;
}

export async function getProductHealth(productId: string, limit = 288): Promise<HealthCheck[]> {
  return (await platformIdentityApi.get<HealthCheck[]>(`/products/${productId}/monitor/health`, { params: { limit } })).data;
}

export async function checkProductNow(productId: string): Promise<HealthCheck> {
  return (await platformIdentityApi.post<HealthCheck>(`/products/${productId}/monitor/check`)).data;
}

export async function setMonitorConfig(
  productId: string, siteUrl: string, healthUrl: string, autoSubscribeExisting?: boolean,
): Promise<void> {
  await platformIdentityApi.post(`/products/${productId}/monitor/config`, {
    site_url: siteUrl, health_url: healthUrl, auto_subscribe_existing: autoSubscribeExisting,
  });
}
