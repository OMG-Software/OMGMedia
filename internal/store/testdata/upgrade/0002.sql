INSERT INTO libraries (id, name, kind, root, writable, dlna_visible) VALUES
    (1, 'Films', 'videos', '/example/films', 1, 1),
    (3, 'Music', 'music', '/example/music', 0, 0); -- there was a 2 once
INSERT INTO items (id, library_id, kind, title, sort_title, artist, album_artist, album, disc, track, series, season, episode, year, taken, duration_ms, added_at) VALUES
    (5, 1, 'video', 'A Film', 'film', '', '', '', 0, 0, '', NULL, NULL, 1999, NULL, 5400000, 1700000000),
    (6, 1, 'video', 'Pilot', 'pilot', '', '', '', 0, 0, 'A Show', 1, 1, 0, NULL, 1500000, 1700000001),
    (7, 1, 'video', 'In the trash', 'in the trash', '', '', '', 0, 0, '', NULL, NULL, 0, NULL, 1000, 1700000002),
    (9, 3, 'audio', 'Ölé', 'ölé', 'Someone', 'Someone', 'An Album', 1, 2, '', NULL, NULL, 2001, NULL, 200000, 1700000003);
INSERT INTO files (id, library_id, item_id, path, size, mtime_ns, fingerprint, sidecar, info, error, scan_version, missing_since) VALUES
    (11, 1, 5, 'A Film (1999).mkv', 1000, 1600000000000000001, 'f11', 'A Film (1999).jpg',
        '{"format":"matroska,webm","duration":5400000000000,"streams":[{"index":0,"type":"video","codec":"hevc"}],"tags":{"title":"A Film"}}', '', 1, NULL),
    (12, 1, 6, 'A Show/S01E01.mkv', 1001, 1600000000000000002, 'f12', '', '{"format":"matroska,webm"}', '', 1, NULL),
    (13, 1, 7, 'gone.mkv', 1002, 1600000000000000003, 'f13', '', '{"format":"matroska,webm"}', '', 1, 1700000100),
    (14, 1, NULL, 'broken.mkv', 5, 1600000000000000004, 'f14', '', NULL, 'it''s damaged', 1, NULL),
    (15, 3, 9, 'An Album/02 Ölé.mp3', 1003, 1600000000000000005, 'f15', '', '{"format":"mp3","tags":{"title":"Ölé","genre":"Jazz;Latin"}}', '', 1, NULL);
INSERT INTO containers (id, library_id, parent_id, kind, key, title, position) VALUES
    (21, 1, NULL, 'series', 'ashow', 'A Show', 0),
    (22, 1, 21, 'season', 'ashow/1', 'Season 1', 1),
    (25, 3, NULL, 'artist', 'someone', 'Someone', 0),
    (26, 3, 25, 'album', 'someone/analbum', 'An Album', 0);
INSERT INTO container_items (container_id, item_id, position) VALUES (22, 6, 1), (26, 9, 1002);
INSERT INTO items_fts (rowid, title, artist, album, series) VALUES
    (5, 'A Film', '', '', ''), (6, 'Pilot', '', '', 'A Show'), (7, 'In the trash', '', '', ''), (9, 'Ölé', 'Someone', 'An Album', '');
