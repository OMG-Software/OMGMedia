INSERT INTO subtitles (id, file_id, path, size, mtime_ns, codec, language, title, is_default, forced, hearing_impaired) VALUES
    (31, 11, 'A Film (1999).en.srt', 100, 1600000000000000006, 'subrip', 'en', '', 0, 0, 1);
UPDATE users SET subtitles = 'en', subtitles_hearing_impaired = 1 WHERE id = 1;
UPDATE devices SET draw_subtitles = 1 WHERE id = 'dlna:11111111-2222-4333-8444-000000000001';
