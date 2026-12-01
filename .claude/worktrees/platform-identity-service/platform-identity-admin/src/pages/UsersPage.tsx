import { useMemo, useState } from 'react';
import { Button, Form, Input, Modal, Select, Space, Table, Tag, message } from 'antd';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from 'react-router-dom';
import type { User } from '../api/types';
import { createUser, getPlainPassword, listAllUsers, setStatus, setSystemRole, updateProfile } from '../api/users';
import { useQueryErrorToast } from '../hooks/useQueryErrorToast';

interface CreateUserFormValues {
  name: string;
  username: string;
  email: string;
  password: string;
  system_role: string;
}

export function UsersPage() {
  const queryClient = useQueryClient();
  const [modalOpen, setModalOpen] = useState(false);
  const [form] = Form.useForm<CreateUserFormValues>();
  const [passwordModalUser, setPasswordModalUser] = useState<User | null>(null);
  const [revealedPassword, setRevealedPassword] = useState<string | null>(null);
  const [setPasswordUser, setSetPasswordUser] = useState<User | null>(null);
  const [setPasswordForm] = Form.useForm<{ password: string }>();

  const { data: users, isLoading, isError, error } = useQuery({ queryKey: ['all-users'], queryFn: () => listAllUsers() });
  useQueryErrorToast(isError, error);

  const [search, setSearch] = useState('');
  const [roleFilter, setRoleFilter] = useState<string | undefined>();
  const [statusFilter, setStatusFilter] = useState<string | undefined>();
  const [shopFilter, setShopFilter] = useState<string | undefined>();
  const [shopRoleFilter, setShopRoleFilter] = useState<string | undefined>();
  const [productFilter, setProductFilter] = useState<string | undefined>();
  const [productStatusFilter, setProductStatusFilter] = useState<string | undefined>();

  const productOptions = useMemo(() => {
    const map = new Map<string, string>();
    (users ?? []).forEach((u) => u.products?.forEach((p) => map.set(p.product_id, p.product_name)));
    return [
      { label: 'Product-u olmayan', value: '__none__' },
      ...[...map].sort((a, b) => a[1].localeCompare(b[1])).map(([value, label]) => ({ label, value })),
    ];
  }, [users]);

  const shopOptions = useMemo(() => {
    const map = new Map<string, string>();
    (users ?? []).forEach((u) => u.shops?.forEach((m) => map.set(m.shop_id, m.shop_name)));
    return [
      { label: 'Mağazası olmayan', value: '__none__' },
      ...[...map].sort((a, b) => a[1].localeCompare(b[1])).map(([value, label]) => ({ label, value })),
    ];
  }, [users]);

  const filteredUsers = useMemo(() => {
    const q = search.trim().toLocaleLowerCase('az');
    return (users ?? []).filter((u) => {
      if (roleFilter && u.system_role !== roleFilter) return false;
      if (statusFilter && u.status !== statusFilter) return false;
      if (shopFilter === '__none__' && (u.shops?.length ?? 0) > 0) return false;
      if (shopFilter && shopFilter !== '__none__' && !u.shops?.some((m) => m.shop_id === shopFilter)) return false;
      if (shopRoleFilter) {
        const inScope = (u.shops ?? []).filter((m) => !shopFilter || shopFilter === '__none__' || m.shop_id === shopFilter);
        if (!inScope.some((m) => m.shop_role === shopRoleFilter)) return false;
      }
      if (productFilter === '__none__' && (u.products?.length ?? 0) > 0) return false;
      if (productFilter || productStatusFilter) {
        const inScope = (u.products ?? []).filter((p) => !productFilter || productFilter === '__none__' || p.product_id === productFilter);
        if (productFilter && productFilter !== '__none__' && inScope.length === 0) return false;
        if (productStatusFilter === 'admin' && !(inScope.length > 0 && (u.system_role === 'admin' || u.system_role === 'superadmin'))) return false;
        if (productStatusFilter === 'customer' && !(inScope.length > 0 && u.system_role === 'user')) return false;
        if (productStatusFilter === 'active' && !inScope.some((p) => p.subscripted)) return false;
        if (productStatusFilter === 'inactive' && !inScope.some((p) => !p.subscripted)) return false;
      }
      if (!q) return true;
      return [u.name, u.username, u.email, ...(u.shops?.map((m) => m.shop_name) ?? []), ...(u.products?.map((p) => p.product_name) ?? [])]
        .some((v) => v?.toLocaleLowerCase('az').includes(q));
    });
  }, [users, search, roleFilter, statusFilter, shopFilter, shopRoleFilter, productFilter, productStatusFilter]);

  const hasFilters = !!(search || roleFilter || statusFilter || shopFilter || shopRoleFilter || productFilter || productStatusFilter);

  const invalidate = () => queryClient.invalidateQueries({ queryKey: ['all-users'] });

  const createMutation = useMutation({
    mutationFn: (values: CreateUserFormValues) =>
      createUser(values.name, values.username, values.email, values.password, values.system_role),
    onSuccess: () => {
      message.success('İstifadəçi yaradıldı');
      setModalOpen(false);
      form.resetFields();
      invalidate();
    },
    onError: (err) => message.error(err instanceof Error ? err.message : 'Xəta baş verdi'),
  });

  const roleMutation = useMutation({
    mutationFn: ({ userId, role }: { userId: string; role: string }) => setSystemRole(userId, role),
    onSuccess: () => {
      message.success('Sistem rolu dəyişdirildi');
      invalidate();
    },
    onError: (err) => message.error(err instanceof Error ? err.message : 'Xəta baş verdi'),
  });

  const statusMutation = useMutation({
    mutationFn: ({ userId, status }: { userId: string; status: string }) => setStatus(userId, status),
    onSuccess: () => {
      message.success('Status dəyişdirildi');
      invalidate();
    },
    onError: (err) => message.error(err instanceof Error ? err.message : 'Xəta baş verdi'),
  });

  const revealPasswordMutation = useMutation({
    mutationFn: (userId: string) => getPlainPassword(userId),
    onSuccess: (data) => setRevealedPassword(data.password),
    onError: (err) => {
      message.error(err instanceof Error ? err.message : 'Xəta baş verdi');
      setPasswordModalUser(null);
    },
  });

  const setPasswordMutation = useMutation({
    mutationFn: ({ userId, password }: { userId: string; password: string }) =>
      updateProfile(userId, { password }),
    onSuccess: () => {
      message.success('Şifrə təyin edildi');
      setSetPasswordUser(null);
      setPasswordForm.resetFields();
      invalidate();
    },
    onError: (err) => message.error(err instanceof Error ? err.message : 'Xəta baş verdi'),
  });

  const columns = [
    { title: 'Ad', dataIndex: 'name' },
    { title: 'Username', dataIndex: 'username' },
    { title: 'Email', dataIndex: 'email' },
    { title: 'Sistem rolu', dataIndex: 'system_role' },
    {
      title: 'Status',
      dataIndex: 'status',
      render: (status: string) => (status === 'ACTIVE' ? <Tag color="green">ACTIVE</Tag> : <Tag color="red">IN_ACTIVE</Tag>),
    },
    {
      title: 'Product',
      render: (_: unknown, record: User) =>
        record.products && record.products.length > 0 ? (
          <Space wrap size={4}>
            {record.products.map((p) => (
              <Link key={p.product_id} to={`/products/${p.product_id}`}>
                <Tag color={p.subscripted ? 'blue' : 'default'}>{p.product_name}</Tag>
              </Link>
            ))}
          </Space>
        ) : (
          '—'
        ),
    },
    {
      title: 'Mağaza',
      render: (_: unknown, record: User) =>
        record.shops && record.shops.length > 0 ? (
          <Space direction="vertical" size="small">
            {record.shops.map((m) => (
              <Link key={m.id} to={`/shops/${m.shop_id}/members`}>
                {m.shop_name} ({m.shop_role})
              </Link>
            ))}
          </Space>
        ) : (
          <span style={{ color: '#999' }}>—</span>
        ),
    },
    {
      title: 'Əməliyyat',
      render: (_: unknown, record: User) => (
        <Space direction="vertical">
          <Space>
            <Button
              size="small"
              disabled={record.system_role === 'superadmin'}
              onClick={() => roleMutation.mutate({ userId: record.id, role: 'superadmin' })}
            >
              Superadmin et
            </Button>
            <Button
              size="small"
              disabled={record.system_role === 'admin'}
              onClick={() => roleMutation.mutate({ userId: record.id, role: 'admin' })}
            >
              Admin et
            </Button>
            <Button
              size="small"
              disabled={record.system_role === 'user'}
              onClick={() => roleMutation.mutate({ userId: record.id, role: 'user' })}
            >
              User et
            </Button>
          </Space>
          <Button
            size="small"
            danger={record.status === 'ACTIVE'}
            onClick={() =>
              statusMutation.mutate({ userId: record.id, status: record.status === 'ACTIVE' ? 'IN_ACTIVE' : 'ACTIVE' })
            }
          >
            {record.status === 'ACTIVE' ? 'Deaktiv et' : 'Aktiv et'}
          </Button>
          <Button
            size="small"
            onClick={() => {
              setPasswordModalUser(record);
              setRevealedPassword(null);
              revealPasswordMutation.mutate(record.id);
            }}
          >
            Şifrə
          </Button>
          <Button size="small" onClick={() => setSetPasswordUser(record)}>
            Şifrə təyin et
          </Button>
        </Space>
      ),
    },
  ];

  return (
    <>
      <Button type="primary" onClick={() => setModalOpen(true)} style={{ marginBottom: 16 }}>
        Yeni istifadəçi
      </Button>
      <Space wrap style={{ marginBottom: 16, width: '100%' }}>
        <Input.Search
          allowClear
          placeholder="Ad, username, email və ya mağaza üzrə axtar"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          style={{ width: 340, maxWidth: '100%' }}
        />
        <Select
          allowClear
          placeholder="Sistem rolu"
          value={roleFilter}
          onChange={setRoleFilter}
          style={{ width: 160 }}
          options={['superadmin', 'admin', 'user'].map((r) => ({ label: r, value: r }))}
        />
        <Select
          allowClear
          placeholder="Status"
          value={statusFilter}
          onChange={setStatusFilter}
          style={{ width: 140 }}
          options={[
            { label: 'ACTIVE', value: 'ACTIVE' },
            { label: 'IN_ACTIVE', value: 'IN_ACTIVE' },
          ]}
        />
        <Select
          allowClear
          showSearch
          optionFilterProp="label"
          placeholder="Mağaza"
          value={shopFilter}
          onChange={setShopFilter}
          style={{ width: 200 }}
          options={shopOptions}
        />
        <Select
          allowClear
          placeholder="Mağaza rolu"
          value={shopRoleFilter}
          onChange={setShopRoleFilter}
          style={{ width: 150 }}
          options={[
            { label: 'shop-admin', value: 'shop-admin' },
            { label: 'shop-user', value: 'shop-user' },
          ]}
        />
        <Select
          allowClear
          showSearch
          optionFilterProp="label"
          placeholder="Product"
          value={productFilter}
          onChange={setProductFilter}
          style={{ width: 200 }}
          options={productOptions}
        />
        <Select
          allowClear
          placeholder="Product statusu"
          value={productStatusFilter}
          onChange={setProductStatusFilter}
          style={{ width: 190 }}
          options={[
            { label: 'Product admini', value: 'admin' },
            { label: 'Müştəri (user)', value: 'customer' },
            { label: 'Abunə aktiv', value: 'active' },
            { label: 'Abunə deaktiv', value: 'inactive' },
          ]}
        />
        {hasFilters && (
          <Button
            onClick={() => {
              setSearch('');
              setRoleFilter(undefined);
              setStatusFilter(undefined);
              setShopFilter(undefined);
              setShopRoleFilter(undefined);
              setProductFilter(undefined);
              setProductStatusFilter(undefined);
            }}
          >
            Təmizlə
          </Button>
        )}
        <span style={{ color: '#888' }}>
          {filteredUsers.length} / {users?.length ?? 0} istifadəçi
        </span>
      </Space>
      <Table
        rowKey="id"
        loading={isLoading}
        dataSource={filteredUsers}
        columns={columns}
        pagination={{ showSizeChanger: true, defaultPageSize: 20 }}
      />
      <Modal
        title="Yeni istifadəçi"
        open={modalOpen}
        onCancel={() => setModalOpen(false)}
        onOk={() => form.submit()}
        confirmLoading={createMutation.isPending}
      >
        <Form form={form} layout="vertical" onFinish={(values) => createMutation.mutate(values)}>
          <Form.Item name="name" label="Ad" rules={[{ required: true }]}>
            <Input />
          </Form.Item>
          <Form.Item name="username" label="Username" rules={[{ required: true }]}>
            <Input />
          </Form.Item>
          <Form.Item name="email" label="Email" rules={[{ required: true, type: 'email' }]}>
            <Input />
          </Form.Item>
          <Form.Item name="password" label="Şifrə" rules={[{ required: true }]}>
            <Input.Password />
          </Form.Item>
          <Form.Item name="system_role" label="Sistem rolu" rules={[{ required: true }]} initialValue="user">
            <Select
              options={[
                { label: 'user', value: 'user' },
                { label: 'admin', value: 'admin' },
                { label: 'superadmin', value: 'superadmin' },
              ]}
            />
          </Form.Item>
        </Form>
      </Modal>
      <Modal
        title={passwordModalUser ? `${passwordModalUser.name} — Şifrə` : ''}
        open={!!passwordModalUser}
        onCancel={() => setPasswordModalUser(null)}
        footer={null}
      >
        {revealPasswordMutation.isPending ? (
          <p>Yüklənir...</p>
        ) : revealedPassword === '' ? (
          <p style={{ color: '#999' }}>
            Bu istifadəçinin şifrəsi bu funksiya əlavə olunmazdan əvvəl təyin edilib, saxlanılmayıb.
          </p>
        ) : (
          <Input.Password
            value={revealedPassword ?? ''}
            readOnly
            visibilityToggle
          />
        )}
      </Modal>
      <Modal
        title={setPasswordUser ? `${setPasswordUser.name} — Yeni şifrə` : ''}
        open={!!setPasswordUser}
        onCancel={() => {
          setSetPasswordUser(null);
          setPasswordForm.resetFields();
        }}
        onOk={() => setPasswordForm.submit()}
        confirmLoading={setPasswordMutation.isPending}
        okText="Təyin et"
        cancelText="Ləğv et"
      >
        <Form
          form={setPasswordForm}
          layout="vertical"
          onFinish={(values) => {
            if (setPasswordUser) {
              setPasswordMutation.mutate({ userId: setPasswordUser.id, password: values.password });
            }
          }}
        >
          <Form.Item name="password" label="Yeni şifrə" rules={[{ required: true, message: 'Şifrə daxil edin' }]}>
            <Input.Password />
          </Form.Item>
        </Form>
      </Modal>
    </>
  );
}
