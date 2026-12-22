INSERT INTO users (id, name, password_hash, role, created_at) VALUES
    (1, 'Ann', '@HASH@', 'admin', 1700000000),
    (4, 'bob', 'none', 'viewer', 1700000001);
INSERT INTO web_sessions (token_hash, user_id, expires_at) VALUES (x'0102', 1, 4000000000);
INSERT INTO watch_state (user_id, item_id, position_ms, completed, updated_at) VALUES (1, 5, 61000, 0, 1700000200), (4, 6, 0, 1, 1700000201);
