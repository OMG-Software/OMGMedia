INSERT INTO app_passwords (id, user_id, name, hash, sealed, created_at, used_at, used_by) VALUES (61, 1, 'Phone', x'@APPHASH@', x'@SEALED@', 1700000500, 1700000600, 'App');
INSERT INTO item_stars (user_id, item_id, starred_at) VALUES (1, 9, 1700000700);
INSERT INTO container_stars (user_id, container_id, starred_at) VALUES (1, 26, 1700000701);
UPDATE watch_state SET plays = 3, played_at = 1700000201 WHERE user_id = 4;
INSERT INTO play_queues (user_id, current, position_ms, changed_at, changed_by) VALUES (1, 0, 5000, 1700000800, 'App');
INSERT INTO play_queue_items (user_id, place, item_id) VALUES (1, 0, 9);
