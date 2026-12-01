import { platformIdentityApi } from './httpClients';

export type LoginMethod = 'tin' | 'username' | 'fin' | 'phone';

export const LOGIN_METHOD_LABELS: Record<LoginMethod, string> = {
  tin: 'VÖEN',
  username: 'İstifadəçi adı',
  fin: 'FİN kod',
  phone: 'Telefon',
};

export interface ShopPortal {
  shop_id: string;
  name: string;
  product_id: string;
  slug: string;
  kind: '' | 'diler' | 'magaza';
  login_methods: LoginMethod[];
  login_url: string;
  max_failed_attempts: number;
  lock_minutes: number;
  members?: MemberIdentifiers[];
}

export interface MemberIdentifiers {
  user_id: string;
  name: string;
  username: string;
  tin: string;
  fin: string;
  phone: string;
}

export async function getShopPortal(shopId: string): Promise<ShopPortal> {
  return (await platformIdentityApi.get<ShopPortal>(`/shops/${shopId}/portal`)).data;
}

export async function updateShopPortal(
  shopId: string,
  body: {
    product_id: string;
    slug: string;
    kind: string;
    login_methods: LoginMethod[];
    max_failed_attempts?: number;
    lock_minutes?: number;
  }
): Promise<ShopPortal> {
  return (await platformIdentityApi.post<ShopPortal>(`/shops/${shopId}/portal`, body)).data;
}

export async function setMemberIdentifiers(
  shopId: string,
  userId: string,
  body: { tin: string; fin: string; phone: string }
): Promise<void> {
  await platformIdentityApi.post(`/shops/${shopId}/members/${userId}/identifiers`, body);
}
