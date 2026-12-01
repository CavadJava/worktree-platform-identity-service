import { useEffect, useState } from 'react';
import { Alert, Button, Card, Checkbox, Form, Input, InputNumber, Select, Space, Table, Typography, message } from 'antd';
import { CopyOutlined } from '@ant-design/icons';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  LOGIN_METHOD_LABELS, getShopPortal, setMemberIdentifiers, updateShopPortal,
  type LoginMethod, type MemberIdentifiers,
} from '../api/portal';
import { listProducts } from '../api/products';

const errMsg = (e: unknown) => (e instanceof Error ? e.message : 'Xəta baş verdi');

function IdentifierRow({ shopId, member, required }: { shopId: string; member: MemberIdentifiers; required: LoginMethod[] }) {
  const queryClient = useQueryClient();
  const [tin, setTin] = useState(member.tin);
  const [fin, setFin] = useState(member.fin);
  const [phone, setPhone] = useState(member.phone);
  const dirty = tin !== member.tin || fin !== member.fin || phone !== member.phone;
  const save = useMutation({
    mutationFn: () => setMemberIdentifiers(shopId, member.user_id, { tin, fin, phone }),
    onSuccess: () => {
      message.success('Yadda saxlandı');
      queryClient.invalidateQueries({ queryKey: ['shop-portal', shopId] });
    },
    onError: (e) => message.error(errMsg(e)),
  });
  const warn = (m: LoginMethod, v: string) => (required.includes(m) && !v ? 'warning' : undefined);
  return (
    <Space wrap>
      <Input style={{ width: 130 }} placeholder="VÖEN" value={tin} status={warn('tin', tin)} onChange={(e) => setTin(e.target.value)} />
      <Input style={{ width: 110 }} placeholder="FİN" value={fin} status={warn('fin', fin)} onChange={(e) => setFin(e.target.value.toUpperCase())} />
      <Input style={{ width: 150 }} placeholder="Telefon" value={phone} status={warn('phone', phone)} onChange={(e) => setPhone(e.target.value)} />
      <Button size="small" type="primary" disabled={!dirty} loading={save.isPending} onClick={() => save.mutate()}>
        Saxla
      </Button>
    </Space>
  );
}

export function ShopPortalPanel({ shopId, isSuperadmin, canManage }: { shopId: string; isSuperadmin: boolean; canManage: boolean }) {
  const queryClient = useQueryClient();
  const [form] = Form.useForm<{
    product_id: string;
    slug: string;
    kind: string;
    login_methods: LoginMethod[];
    max_failed_attempts: number;
    lock_minutes: number;
  }>();
  const { data: portal, isLoading, error } = useQuery({ queryKey: ['shop-portal', shopId], queryFn: () => getShopPortal(shopId) });
  const { data: products } = useQuery({ queryKey: ['products-all'], queryFn: () => listProducts(), enabled: isSuperadmin });

  useEffect(() => {
    if (portal) {
      form.setFieldsValue({
        product_id: portal.product_id || undefined,
        slug: portal.slug,
        kind: portal.kind || undefined,
        login_methods: portal.login_methods,
        max_failed_attempts: portal.max_failed_attempts,
        lock_minutes: portal.lock_minutes,
      });
    }
  }, [portal, form]);

  const save = useMutation({
    mutationFn: (v: {
      product_id?: string;
      slug?: string;
      kind?: string;
      login_methods?: LoginMethod[];
      max_failed_attempts?: number;
      lock_minutes?: number;
    }) =>
      updateShopPortal(shopId, {
        product_id: v.product_id ?? '',
        slug: v.slug ?? '',
        kind: v.kind ?? '',
        login_methods: v.login_methods ?? [],
        max_failed_attempts: v.max_failed_attempts,
        lock_minutes: v.lock_minutes,
      }),
    onSuccess: () => {
      message.success('Sub-mağaza ayarları yadda saxlandı');
      queryClient.invalidateQueries({ queryKey: ['shop-portal', shopId] });
    },
    onError: (e) => message.error(errMsg(e)),
  });

  if (error) return <Alert type="error" showIcon message="Sub-mağaza ayarları yüklənmədi" description={errMsg(error)} />;

  const methods = portal?.login_methods ?? [];

  return (
    <Card title="Sub-mağaza girişi" loading={isLoading} style={{ marginTop: 24 }}>
      {portal?.login_url && (
        <Space style={{ marginBottom: 16 }} wrap>
          <Typography.Text strong>Giriş linki:</Typography.Text>
          <a href={portal.login_url} target="_blank" rel="noreferrer">{portal.login_url}</a>
          <Button
            size="small"
            icon={<CopyOutlined />}
            onClick={() => navigator.clipboard.writeText(portal.login_url).then(() => message.success('Kopyalandı'))}
          />
        </Space>
      )}
      <Form form={form} layout="vertical" style={{ maxWidth: 560 }} onFinish={(v) => save.mutate(v)} disabled={!canManage}>
        {isSuperadmin && (
          <>
            <Form.Item name="product_id" label="Sistem (product)" extra="Məs. masinbaz.az">
              <Select allowClear showSearch optionFilterProp="label" options={products?.map((p) => ({ label: p.name, value: p.id }))} />
            </Form.Item>
            <Form.Item name="kind" label="Növ">
              <Select allowClear options={[{ label: 'Diler', value: 'diler' }, { label: 'Mağaza', value: 'magaza' }]} />
            </Form.Item>
            <Form.Item
              name="slug"
              label="URL kodu (slug)"
              extra="Kiçik hərf, rəqəm və '-' (3-41 simvol). Məs. avto-baku → /m/avto-baku/giris"
              rules={[{ pattern: /^[a-z0-9][a-z0-9-]{2,40}$/, message: 'Yalnız a-z, 0-9, - (3-41 simvol)' }]}
            >
              <Input placeholder="avto-baku" />
            </Form.Item>
          </>
        )}
        <Form.Item name="login_methods" label="Bu sub-mağazaya nə ilə daxil olunsun?">
          <Checkbox.Group
            options={(Object.keys(LOGIN_METHOD_LABELS) as LoginMethod[]).map((m) => ({ label: LOGIN_METHOD_LABELS[m], value: m }))}
          />
        </Form.Item>
        {isSuperadmin && (
          <Space wrap align="start">
            <Form.Item
              name="max_failed_attempts"
              label="Yanlış şifrə limiti"
              extra="Neçə yanlış cəhddən sonra blok (0 = blok yoxdur)"
              rules={[{ required: true }]}
            >
              <InputNumber min={0} max={100} addonAfter="cəhd" />
            </Form.Item>
            <Form.Item name="lock_minutes" label="Blok müddəti" extra="Hesab bu müddətə bağlanır" rules={[{ required: true }]}>
              <InputNumber min={1} max={1440} addonAfter="dəqiqə" />
            </Form.Item>
          </Space>
        )}
        {!isSuperadmin && portal && (
          <Typography.Paragraph type="secondary">
            Blok: {portal.max_failed_attempts > 0 ? `${portal.max_failed_attempts} yanlış cəhddən sonra ${portal.lock_minutes} dəqiqə` : 'yoxdur'}
          </Typography.Paragraph>
        )}
        {canManage && (
          <Button type="primary" htmlType="submit" loading={save.isPending}>
            Yadda saxla
          </Button>
        )}
      </Form>

      {portal && (
        <div style={{ marginTop: 24 }}>
          <Typography.Title level={5}>Üzvlərin giriş identifikatorları</Typography.Title>
          {methods.length > 0 && (
            <Typography.Paragraph type="secondary">
              Giriş üsulları: {methods.map((m) => LOGIN_METHOD_LABELS[m]).join(', ')}. Sarı xana — həmin üsul üçün məlumat boşdur, o üzv
              bu üsulla daxil ola bilməz. Şifrəni üzvlər cədvəlində "Şifrə təyin et" ilə dəyişin.
            </Typography.Paragraph>
          )}
          <Table<MemberIdentifiers>
            rowKey="user_id"
            size="small"
            pagination={false}
            scroll={{ x: true }}
            dataSource={portal.members ?? []}
            columns={[
              { title: 'Ad', dataIndex: 'name' },
              { title: 'İstifadəçi adı', dataIndex: 'username' },
              {
                title: 'VÖEN / FİN / Telefon',
                render: (_, m) =>
                  canManage ? (
                    <IdentifierRow key={`${m.user_id}-${m.tin}-${m.fin}-${m.phone}`} shopId={shopId} member={m} required={methods} />
                  ) : (
                    [m.tin, m.fin, m.phone].filter(Boolean).join(' · ') || '—'
                  ),
              },
            ]}
          />
        </div>
      )}
    </Card>
  );
}
