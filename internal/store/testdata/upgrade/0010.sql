UPDATE libraries SET prepare = 'all' WHERE id = 1;
INSERT INTO prepared (id, file_id, fingerprint, state, wanted, asked_at, attempts, error, folder, name, size, info, sound, picture_kept, made_at, played_at) VALUES
    (71, 11, 'f11', 'ready', 2, 1700000900, 1, '', '/example/copies', 'omgmedia-aaaaaaaaaaaaaaaaaaaaaaaaaa.mp4', 900, '{"format":"mov"}', 1, 0, 1700001000, 1700001100),
    (72, 12, 'f12', 'deleted', 0, 1700000901, 0, '', '', '', 0, NULL, -1, 0, 0, 0);
