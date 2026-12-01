import { useEffect } from 'react';
import { Link, useParams } from 'react-router-dom';
import {
  Alert, Badge, Button, Card, Col, Descriptions, Empty, Form, Input, List, Row, Space, Statistic, Switch, Table, Tabs, Tag, Tooltip, message,
} from 'antd';
import { ArrowLeftOutlined, LinkOutlined, ReloadOutlined, SyncOutlined } from '@ant-design/icons';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  checkProductNow, getProductActivity, getProductHealth, getProductOverview, setMonitorConfig,
  type HealthCheck, type ProductActivity,
} from '../api/monitor';
import { listProductCustomers, listSubprojects } from '../api/products';
import type { ProductCustomer, Subproject } from '../api/types';

const fmt = (iso?: string | null) => (iso ? new Date(iso).toLocaleString('az-AZ') : '—');
const pct = (v: number | null | undefined) => (v == null ? '—' : `${v.toFixed(2)}%`);

function DailyBars({ daily }: { daily: { day: string; events: number; unique_users: number }[] }) {
  const max = Math.max(1, ...daily.map((d) => d.unique_users));
  return (
    <div style={{ display: 'flex', alignItems: 'flex-end', gap: 3, height: 120, paddingTop: 8 }}>
      {daily.map((d) => (
        <Tooltip key={d.day} title={`${d.day}: ${d.unique_users} istifadəçi, ${d.events} giriş`}>
          <div style={{ flex: 1, display: 'flex', flexDirection: 'column', justifyContent: 'flex-end', height: '100%' }}>
            <div
              style={{
                height: `${(d.unique_users / max) * 100}%`,
                minHeight: d.unique_users ? 3 : 1,
                background: d.unique_users ? '#1677ff' : '#e5e7eb',
                borderRadius: 2,
              }}
            />
          </div>
        </Tooltip>
      ))}
    </div>
  );
}

function UptimeStrip({ checks }: { checks: HealthCheck[] }) {
  const ordered = [...checks].reverse();
  if (!ordered.length) return <Empty description="Hələ yoxlama yoxdur" image={Empty.PRESENTED_IMAGE_SIMPLE} />;
  return (
    <div style={{ display: 'flex', gap: 2, flexWrap: 'wrap' }}>
      {ordered.map((c) => (
        <Tooltip
          key={c.checked_at}
          title={`${fmt(c.checked_at)} — ${c.up ? 'UP' : 'DOWN'} ${c.status_code || ''} ${c.latency_ms}ms ${c.error}`}
        >
          <div style={{ width: 6, height: 24, borderRadius: 2, background: c.up ? '#52c41a' : '#ff4d4f' }} />
        </Tooltip>
      ))}
    </div>
  );
}

type ConfigValues = { site_url: string; health_url: string; auto_subscribe_existing: boolean };

export function ProductMonitorPage() {
  const { id = '' } = useParams();
  const queryClient = useQueryClient();
  const [configForm] = Form.useForm<ConfigValues>();

  const overview = useQuery({ queryKey: ['monitor', id], queryFn: () => getProductOverview(id), refetchInterval: 60_000 });
  const activity = useQuery({ queryKey: ['monitor-activity', id], queryFn: () => getProductActivity(id), refetchInterval: 60_000 });
  const health = useQuery({ queryKey: ['monitor-health', id], queryFn: () => getProductHealth(id), refetchInterval: 60_000 });
  const customers = useQuery({ queryKey: ['customers', id], queryFn: () => listProductCustomers(id) });
  const subprojects = useQuery({ queryKey: ['subprojects', id], queryFn: () => listSubprojects(id) });

  useEffect(() => {
    if (overview.data) configForm.setFieldsValue({
      site_url: overview.data.site_url,
      health_url: overview.data.health_url,
      auto_subscribe_existing: overview.data.auto_subscribe_existing,
    });
  }, [overview.data, configForm]);

  const refreshAll = () => queryClient.invalidateQueries({ predicate: (q) => String(q.queryKey[0]).startsWith('monitor') });

  const checkMutation = useMutation({
    mutationFn: () => checkProductNow(id),
    onSuccess: (r) => {
      message[r.up ? 'success' : 'error'](r.up ? `UP — ${r.latency_ms}ms` : `DOWN — ${r.error}`);
      refreshAll();
    },
    onError: (e) => message.error(e instanceof Error ? e.message : 'Xəta'),
  });

  const configMutation = useMutation({
    mutationFn: (v: ConfigValues) => setMonitorConfig(id, v.site_url ?? '', v.health_url ?? '', !!v.auto_subscribe_existing),
    onSuccess: () => {
      message.success('Yadda saxlandı');
      refreshAll();
    },
    onError: (e) => message.error(e instanceof Error ? e.message : 'Xəta'),
  });

  if (overview.error) {
    return <Alert type="error" showIcon message="Yüklənmədi" description={(overview.error as Error).message} />;
  }

  const o = overview.data;
  const s = o?.stats;
  const last = o?.last_health;
  const hasUrl = !!(o?.site_url || o?.health_url);

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      <Space wrap style={{ justifyContent: 'space-between', width: '100%' }}>
        <Space wrap>
          <Link to="/products"><ArrowLeftOutlined /> Product-lar</Link>
          <h2 style={{ margin: 0 }}>{o?.name ?? '...'}</h2>
          {hasUrl && last ? (
            <Badge status={last.up ? 'success' : 'error'} text={last.up ? 'Onlayn' : 'Oflayn'} />
          ) : (
            <Tag>URL təyin edilməyib</Tag>
          )}
          {o?.site_url && (
            <a href={o.site_url} target="_blank" rel="noreferrer"><LinkOutlined /> {o.site_url}</a>
          )}
        </Space>
        <Space>
          <Button icon={<ReloadOutlined />} onClick={refreshAll}>Yenilə</Button>
          <Button icon={<SyncOutlined />} disabled={!hasUrl} loading={checkMutation.isPending} onClick={() => checkMutation.mutate()}>
            İndi yoxla
          </Button>
        </Space>
      </Space>

      <Row gutter={[16, 16]}>
        <Col xs={12} md={6}><Card loading={!s}><Statistic title="Abunəçilər" value={s?.total_subscribers} suffix={<small>/ {s?.active_subscribers} aktiv</small>} /></Card></Col>
        <Col xs={12} md={6}><Card loading={!s}><Statistic title="Yeni (7 gün / 30 gün)" value={`${s?.new_subscribers_7d ?? 0} / ${s?.new_subscribers_30d ?? 0}`} /></Card></Col>
        <Col xs={12} md={6}><Card loading={!s}><Statistic title="Aktiv istifadəçi (24s / 7g / 30g)" value={`${s?.unique_users_24h ?? 0} / ${s?.unique_users_7d ?? 0} / ${s?.unique_users_30d ?? 0}`} /></Card></Col>
        <Col xs={12} md={6}><Card loading={!o}><Statistic title="Uptime (24s / 7g)" value={`${pct(o?.uptime_24h)} / ${pct(o?.uptime_7d)}`} /></Card></Col>
      </Row>

      <Card title="Son 30 gün — günlük aktiv istifadəçi" extra={<span>Son aktivlik: {fmt(s?.last_activity_at)}</span>}>
        {o && <DailyBars daily={o.daily} />}
      </Card>

      <Card>
        <Tabs
          items={[
            {
              key: 'activity',
              label: 'Giriş aktivliyi',
              children: (
                <Table<ProductActivity>
                  rowKey="id"
                  size="small"
                  loading={activity.isLoading}
                  dataSource={activity.data ?? []}
                  scroll={{ x: true }}
                  locale={{ emptyText: 'Hələ aktivlik yoxdur — client app /products/{id}/access çağıranda yazılır' }}
                  columns={[
                    { title: 'Vaxt', dataIndex: 'created_at', render: fmt },
                    { title: 'İstifadəçi', render: (_, a) => `${a.name} (${a.username})` },
                    { title: 'IP', dataIndex: 'ip_address' },
                    { title: 'Cihaz', dataIndex: 'user_agent', ellipsis: true },
                  ]}
                />
              ),
            },
            {
              key: 'uptime',
              label: 'Uptime / health',
              children: (
                <Space direction="vertical" style={{ width: '100%' }} size={16}>
                  {last && (
                    <Descriptions size="small" column={{ xs: 1, md: 4 }} bordered>
                      <Descriptions.Item label="Status">{last.up ? <Tag color="green">UP</Tag> : <Tag color="red">DOWN</Tag>}</Descriptions.Item>
                      <Descriptions.Item label="HTTP">{last.status_code || '—'}</Descriptions.Item>
                      <Descriptions.Item label="Gecikmə">{last.latency_ms} ms</Descriptions.Item>
                      <Descriptions.Item label="Son yoxlama">{fmt(last.checked_at)}</Descriptions.Item>
                    </Descriptions>
                  )}
                  <UptimeStrip checks={health.data ?? []} />
                  <Table<HealthCheck>
                    rowKey="checked_at"
                    size="small"
                    dataSource={(health.data ?? []).filter((c) => !c.up).slice(0, 50)}
                    locale={{ emptyText: 'Uğursuz yoxlama yoxdur' }}
                    title={() => 'Son uğursuz yoxlamalar'}
                    columns={[
                      { title: 'Vaxt', dataIndex: 'checked_at', render: fmt },
                      { title: 'HTTP', dataIndex: 'status_code' },
                      { title: 'Xəta', dataIndex: 'error', ellipsis: true },
                    ]}
                  />
                </Space>
              ),
            },
            {
              key: 'customers',
              label: `Müştərilər (${customers.data?.length ?? 0})`,
              children: (
                <Table<ProductCustomer>
                  rowKey="user_id"
                  size="small"
                  loading={customers.isLoading}
                  dataSource={customers.data ?? []}
                  scroll={{ x: true }}
                  columns={[
                    { title: 'Ad', dataIndex: 'name' },
                    { title: 'İstifadəçi adı', dataIndex: 'username' },
                    { title: 'Email', dataIndex: 'email' },
                    { title: 'Rol', dataIndex: 'system_role' },
                    { title: 'Subscripted', dataIndex: 'subscripted', render: (v: boolean) => (v ? <Tag color="green">bəli</Tag> : <Tag>xeyr</Tag>) },
                    { title: 'Qeyd', dataIndex: 'notes' },
                  ]}
                />
              ),
            },
            {
              key: 'subprojects',
              label: 'Daxili layihələr',
              children: (
                <List
                  size="small"
                  dataSource={subprojects.data ?? []}
                  renderItem={(sub: Subproject) => (
                    <List.Item><List.Item.Meta title={sub.name} description={sub.description} /></List.Item>
                  )}
                />
              ),
            },
            {
              key: 'config',
              label: 'Monitorinq ayarları',
              children: (
                <Form form={configForm} layout="vertical" style={{ maxWidth: 560 }} onFinish={(v) => configMutation.mutate(v)}>
                  <Form.Item name="site_url" label="Sayt URL" extra="Məs. https://jira.myteslahubs.com">
                    <Input placeholder="https://..." />
                  </Form.Item>
                  <Form.Item name="health_url" label="Health URL (boşdursa sayt URL yoxlanılır)" extra="Hər 5 dəqiqədən bir yoxlanılır. 5xx və ya cavab yoxdursa DOWN sayılır.">
                    <Input placeholder="https://.../health" />
                  </Form.Item>
                  <Form.Item
                    name="auto_subscribe_existing"
                    label="Mövcud hesablarla giriş"
                    valuePropName="checked"
                    extra="Açıq olduqda sistemdə hesabı olan istənilən istifadəçi bu product-a daxil ola bilər və ilk girişdə avtomatik abunə edilir. Admin tərəfindən söndürülmüş abunəlik yenidən açılmır."
                  >
                    <Switch />
                  </Form.Item>
                  <Button type="primary" htmlType="submit" loading={configMutation.isPending}>Yadda saxla</Button>
                </Form>
              ),
            },
          ]}
        />
      </Card>
    </Space>
  );
}
