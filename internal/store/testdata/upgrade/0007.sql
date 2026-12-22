INSERT INTO metadata_overrides (item_id, field, value) VALUES (5, 'title', 'A Better Name'), (5, 'year', '');
INSERT INTO pictures (hash, data) VALUES ('p1', x'ffd8ffd9');
INSERT INTO item_pictures (item_id, hash) VALUES (5, 'p1');
UPDATE items SET title = 'A Better Name', sort_title = 'better name', year = 0 WHERE id = 5;
UPDATE items_fts SET title = 'A Better Name' WHERE rowid = 5;
UPDATE libraries SET marker = 'm1' WHERE id = 1;
INSERT INTO trash (id, library_id, file_id, moves, deleted_at, user_name) VALUES ('t1', 1, 13, '[["Z29uZS5ta3Y=","Lm9tZ21lZGlhL3RyYXNoL3QxL2dvbmUubWt2"]]', 1700000100, 'Ann');
INSERT INTO uploads (id, library_id, folder, name, size, received, checksum, modified_ms, user_name, updated_at) VALUES
    ('u1', 1, '.', 'new.mkv', 5000, 2000, 7, 1600000000000, 'Ann', 1700000300);
INSERT INTO playlists (id, user_id, name, shared) VALUES (41, 1, 'Evening', 1), (43, 4, 'Mine', 0);
INSERT INTO playlist_items (id, playlist_id, item_id, position) VALUES (51, 41, 6, 1), (52, 41, 5, 2), (53, 41, 6, 3), (54, 43, 9, 1);
