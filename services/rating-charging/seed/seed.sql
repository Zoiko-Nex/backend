-- Rating & Charging Seed Data
INSERT INTO rating.balance_accounts (
    balance_account_id, tenant_id, brand_id, 
    subscriber_id, account_id, customer_id,
    balance_minor_units, currency_code, status
) VALUES (
    'ba000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000000',
    'e79870de-a9a6-4eba-884c-6f24b2ca19ed', 'ad077cf8-7da7-4f59-aa04-60c416edf3f4', '582d0529-d3bb-4a4e-ab7d-83c9730268d0',
    500000, 'USD', 'ACTIVE'
) ON CONFLICT DO NOTHING;

INSERT INTO rating.balance_accounts (
    balance_account_id, tenant_id, brand_id, 
    subscriber_id, account_id, customer_id,
    balance_minor_units, currency_code, status
) VALUES (
    'ba000000-0000-0000-0000-000000000002', '00000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000000',
    'ad077cf8-7da7-4f59-aa04-60c416edf3f4', 'ad077cf8-7da7-4f59-aa04-60c416edf3f4', '582d0529-d3bb-4a4e-ab7d-83c9730268d0',
    1000000, 'USD', 'ACTIVE'
) ON CONFLICT DO NOTHING;
