-- Test-only fixture. The runner creates it inside a disposable transaction.
CREATE TABLE public.orders (
    tenant_id text NOT NULL,
    region text NOT NULL,
    order_id text PRIMARY KEY,
    status text NOT NULL,
    amount integer NOT NULL
);
INSERT INTO public.orders (tenant_id, region, order_id, status, amount) VALUES
    ('A', 'east',  'E01', '待发货', 100),
    ('A', 'east',  'E02', '已发货', 200),
    ('A', 'south', 'S01', '已发货', 300),
    ('B', 'east',  'B01', '待发货', 400);
