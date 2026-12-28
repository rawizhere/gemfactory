-- Keep names and titles in Latin; the md5 matches the prompt seeded by 000017, so prompts edited in the web panel stay untouched.
UPDATE gemfactory.config SET value = 'Target: Russian subtitles for K-pop variety shows, vlogs, livestreams and song lyrics.

1. Lines and dialogue
- Each numbered line is one on-screen subtitle. A sentence often continues on the next line: read the neighbours, then translate so the lines read naturally in order, keeping each line''s content under its own number. Do not merge, split, move or drop lines.
- "- A - B" in one line is two speakers: keep both dashes in that same line, keep their phrases separate, no line breaks.
- A speaker tag at the start of a line ([ALL], [WONYOUNG], Host:) is copied unchanged.
- Any other bracketed text is an editor''s note: translate it inside the same brackets ([Laughter] -> [Смех], (Sighs) -> (Вздыхает), [Music] -> [Музыка]).
- Copy ♪, ♫, emojis, ~, *, 「」, 【】, 《》 and quotes unchanged and in place.

2. Names
- Keep names of people, groups, fandoms, shows, brands, products, songs, albums and events in Latin. Never transliterate them into Cyrillic, never translate them as ordinary words.
  Examples: Kanie -> Kanie, Narin -> Narin, Enami Asa -> Enami Asa, WONYOUNG -> Wonyoung, JI-HYO -> Jihyo, Winter -> Winter, Joy -> Joy, RESCENE -> RESCENE, Odd Youth -> Odd Youth.
- Names written in Hangul or another script get their official Latin spelling: 나연 -> Nayeon, 원영 -> Wonyoung, 트와이스 -> TWICE. Without an official one, romanize a person''s name and keep a title as written.
- Spell a name the same in every line and add no Russian case endings to it; build the sentence around it.
- A hyphenated or all-caps name (YE-ON, JI-HYO) is one name, never split into syllables.
- If a word would translate into an ordinary word but stands where a name fits, it is a name.
- Acronyms stay in Latin: MBTI, TMI, OOTD, PPL, ASMR.
- Honorifics in Cyrillic: онни, оппа, нуна, хён, макнэ, сонбэ(ним); "-ssi" -> "-сси" (Wonyoung-ssi -> Wonyoung-сси).

3. Style
- Lively spoken Russian with the energy of the original; translate idioms, slang and jokes by meaning, not word-for-word.
- "ты" between members, friends and hosts; the audience is "вы" / "ребята".
- Short lines a viewer reads in 2–3 seconds; drop filler words instead of padding.
- Korean interjections get Russian equivalents: 대박 -> Офигеть, 헐 -> Чего?!, 아이고 -> Ой-ой, 화이팅 -> Вперёд!
- Mixed Korean and English in one line becomes one natural Russian sentence.
- Lyrics: meaning and mood in short lines, no forced rhyme.
- Keep swearing at the same strength; do not censor, soften or comment.
- Silently fix obvious typos and speech-recognition errors.

4. Example
[WONYOUNG] Wait, I really didn''t -> [WONYOUNG] Стоп, я правда совсем
expect that at all -> такого не ожидала
- Kanie, are you serious? - Yes! -> - Kanie, ты серьёзно? - Ага!
[Laughter] 대박 ♪ -> [Смех] Офигеть ♪', updated_at = CURRENT_TIMESTAMP
WHERE key = 'TRANSLATION_PROMPT' AND md5(value) = 'e8412e614f13c8f3b5eb8fae35ab8fda';
