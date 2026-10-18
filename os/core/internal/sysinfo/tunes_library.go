package sysinfo

// The big library. Single-voice transcriptions for a one-pin buzzer: the hook of each piece,
// written at concert pitch (sound.tune_shift lifts it to where the piezo sings), lengths in
// milliseconds near the original tempo, a short rest between repeated notes so they are heard
// as two. Public-domain and game jingles are faithful; film, TV and pop hooks are recognisable
// single-line reductions, and the ones marked "(approx.)" were done from memory of the shape.
//
// Kinds: "complete" plays at the end of a print and is what "random" picks from; "alert" is
// under about two seconds for starts, faults and loads; "fun" is on demand.

func init() {
	addTunes(map[string]TuneDef{
		// ---- 80s ----
		"takeonme": {"Take On Me", "complete",
			"F#5:150 F#5:150 D5:150 B4:150 R:150 B4:150 R:150 E5:150 R:150 E5:150 R:150 E5:150 G#5:150 G#5:150 A5:150 B5:150 " +
				"A5:150 A5:150 A5:150 E5:150 R:150 D5:150 R:150 F#5:150 R:150 F#5:150 R:150 F#5:150 E5:150 E5:150 F#5:150 E5:150"},
		"finalcountdown": {"The Final Countdown", "complete",
			"C#6:150 B5:150 C#6:400 F#5:700 R:200 D6:150 C#6:150 D6:300 C#6:300 B5:500 R:200 D6:150 C#6:150 D6:400 F#5:700 R:200 " +
				"B5:150 A5:150 B5:300 A5:300 G#5:300 B5:300 A5:700"},
		"eyeofthetiger": {"Eye of the Tiger (approx.)", "complete",
			"C5:900 R:200 C5:200 Bb4:200 C5:600 R:250 C5:200 Bb4:200 C5:600 R:250 C5:200 Bb4:200 Ab4:600 R:100 Ab4:200 Bb4:200 C5:900"},
		"billiejean": {"Billie Jean", "complete",
			"F#4:250 C#5:250 E5:250 F#5:250 E5:250 C#5:250 B4:250 C#5:250 F#4:250 C#5:250 E5:250 F#5:250 E5:250 C#5:250 B4:250 C#5:250 " +
				"F#4:250 C#5:250 E5:250 F#5:250 E5:250 C#5:250 B4:250 C#5:250"},
		"nevergonna": {"Never Gonna Give You Up", "complete",
			"F5:150 G5:150 Bb5:150 G5:150 D6:450 D6:450 C6:900 R:150 F5:150 G5:150 Bb5:150 G5:150 C6:450 C6:450 Bb5:450 A5:150 G5:300 R:150 " +
				"F5:150 G5:150 Bb5:150 G5:150 Bb5:600 C6:300 A5:450 G5:150 F5:600"},
		"livinonaprayer": {"Livin' on a Prayer (approx.)", "complete",
			"E5:400 E5:200 D5:200 E5:300 R:150 G5:500 R:150 G5:300 A5:300 G5:300 E5:300 R:200 E5:400 E5:200 D5:200 E5:300 R:150 G5:500 R:150 G5:300 A5:300 B5:900"},
		"knightrider": {"Knight Rider (approx.)", "complete",
			"B4:160 R:40 B4:160 R:40 B4:160 D5:160 C#5:160 B4:160 R:40 B4:160 R:40 B4:160 A4:320 R:120 " +
				"B4:160 R:40 B4:160 R:40 B4:160 D5:160 C#5:160 B4:160 R:40 B4:160 R:40 B4:160 E5:480"},
		"jump": {"Jump (approx.)", "complete",
			"C5:250 F5:250 G5:250 C5:250 F5:250 G5:250 C5:250 F5:250 G5:250 A5:250 G5:250 F5:250 R:250 " +
				"C5:250 F5:250 G5:250 C5:250 F5:250 G5:250 Bb5:250 A5:250 G5:250 F5:500"},
		"ghostbusters": {"Ghostbusters (approx.)", "complete",
			"B4:200 B4:200 D5:200 B4:200 A4:200 B4:200 R:200 B4:200 B4:200 D5:200 B4:200 A4:200 G4:200 R:300 " +
				"B4:200 B4:200 D5:200 B4:200 A4:200 B4:200 R:200 D5:200 D5:200 E5:200 D5:200 B4:400"},
		"africa": {"Africa (approx.)", "complete",
			"C#5:300 B4:150 A4:150 B4:300 C#5:300 B4:300 A4:300 R:200 C#5:300 B4:150 A4:150 B4:300 A4:300 G#4:300 F#4:600"},

		// ---- film and TV ----
		"indianajones": {"Raiders March", "complete",
			"E5:250 R:50 F5:150 G5:150 C6:900 R:100 D5:250 E5:150 F5:1100 R:100 G5:250 A5:150 B5:150 F6:900 R:100 A5:250 B5:150 C6:400 D6:400 E6:400"},
		"starwars": {"Star Wars main theme", "complete",
			"G4:300 G4:300 G4:300 C5:1000 G5:1000 F5:150 E5:150 D5:150 C6:1000 G5:500 F5:150 E5:150 D5:150 C6:1000 G5:500 F5:150 E5:150 F5:150 D5:1000"},
		"imperial": {"The Imperial March", "complete",
			"G4:500 G4:500 G4:500 Eb4:350 Bb4:150 G4:500 Eb4:350 Bb4:150 G4:1000 D5:500 D5:500 D5:500 Eb5:350 Bb4:150 Gb4:500 Eb4:350 Bb4:150 G4:1000"},
		"jurassicpark": {"Jurassic Park theme", "complete",
			"Bb4:600 A4:300 Bb4:600 F4:600 Eb4:600 R:200 Bb4:600 A4:300 Bb4:600 F4:600 C5:600 D5:900"},
		"missionimpossible": {"Mission: Impossible", "complete",
			"G4:300 R:150 G4:300 R:150 Bb4:150 C5:150 G4:300 R:150 G4:300 R:150 F4:150 F#4:150 G4:300 R:150 G4:300 R:150 Bb4:150 C5:150 G4:300 R:150 G4:300 R:150 F4:150 F#4:150 " +
				"Bb5:150 G5:300 D5:600 Bb5:150 G5:300 C#5:600 Bb5:150 G5:300 C5:600 Bb4:150 C5:150"},
		"jamesbond": {"James Bond theme (approx.)", "complete",
			"E4:150 F#4:150 R:30 F#4:150 R:30 F#4:150 F#4:300 E4:150 R:30 E4:150 R:30 E4:150 R:30 E4:150 G4:150 R:30 G4:150 R:30 G4:150 G4:300 F#4:150 R:30 F#4:150 R:30 F#4:150 " +
				"E4:150 F#4:150 R:30 F#4:150 R:30 F#4:150 F#4:300 E4:150 R:30 E4:150 R:30 E4:150 R:30 E4:150 G4:150 R:30 G4:150 R:30 G4:150 G4:300 F#4:150 R:30 F#4:150 E4:150 D#5:600 D5:600"},
		"pinkpanther": {"The Pink Panther", "complete",
			"C#5:150 D5:400 R:200 E5:150 F5:400 R:200 C#5:150 D5:150 E5:150 F5:150 B5:150 A5:150 D5:150 F5:150 A5:150 G#5:800 R:300 " +
				"A4:150 Bb4:150 B4:150 C5:150 E5:150 D5:150 G4:150 B4:150 D5:150 C#5:800"},
		"xfiles": {"The X-Files", "complete",
			"A4:400 E5:400 D5:400 E5:400 A5:400 E5:800 R:200 A4:400 E5:400 D5:400 E5:400 A5:400 E5:800"},
		"inspectorgadget": {"Inspector Gadget", "complete",
			"D5:250 E5:250 F5:250 F#5:250 G5:500 R:150 A5:250 D6:750 R:150 D5:250 E5:250 F5:250 F#5:250 G5:500 R:150 C6:250 B5:750 R:150 " +
				"D6:250 C6:250 B5:250 Bb5:250 A5:1000"},
		"tosfanfare": {"Star Trek (original series) fanfare (approx.)", "complete",
			"B4:600 E5:900 R:100 D5:300 G5:1400 R:200 F#5:300 E5:300 B4:300 A5:1400"},
		"tngfanfare": {"Star Trek: The Next Generation fanfare (approx.)", "complete",
			"D4:400 G4:400 C5:1000 R:100 B4:300 A4:300 G4:300 D5:1200 R:200 E5:300 D5:300 C5:300 G5:1400"},
		"jeopardy": {"Jeopardy! think music", "complete",
			"C5:400 F5:400 C5:400 F4:400 C5:400 F5:400 C5:800 R:100 C5:400 F5:400 C5:400 F5:400 A5:300 G5:300 F5:300 E5:300 D5:300 C#5:300"},

		// ---- cartoons ----
		"simpsons": {"The Simpsons", "complete",
			"C5:600 E5:400 F#5:400 A5:300 G5:600 E5:300 C5:300 A4:200 F#4:200 R:30 F#4:200 R:30 F#4:200 G4:600 R:200 F#4:200 R:30 F#4:200 R:30 F#4:200 G4:300 Bb4:300 B4:800"},
		"flintstones": {"The Flintstones (approx.)", "complete",
			"G5:300 C5:200 R:30 C5:200 D5:200 G5:300 E5:300 C5:200 D5:200 C5:200 A4:200 D5:200 C5:400 R:200 " +
				"G5:300 C5:200 R:30 C5:200 D5:200 G5:300 E5:300 C5:200 D5:200 C5:200 A4:200 G4:200 C5:600"},
		"scoobydoo": {"Scooby-Doo, Where Are You! (approx.)", "complete",
			"G5:200 R:30 G5:200 E5:200 G5:200 R:120 G5:200 E5:200 D5:400 R:200 D5:200 E5:200 G5:200 A5:200 G5:200 E5:200 D5:200 C5:600"},
		"tmnt": {"Teenage Mutant Ninja Turtles (approx.)", "complete",
			"A4:180 R:30 A4:180 R:30 A4:180 R:30 A4:180 C5:180 R:30 C5:180 B4:180 A4:180 R:200 A4:180 R:30 A4:180 R:30 A4:180 R:30 A4:180 C5:180 R:30 C5:180 B4:180 A4:180 R:200 " +
				"E5:180 R:30 E5:180 D5:180 C5:180 D5:180 R:30 D5:180 C5:180 A4:500"},
		"ducktales": {"DuckTales (approx.)", "complete",
			"D5:200 E5:200 F5:200 A5:400 G5:200 F5:200 E5:200 D5:400 R:200 D5:200 E5:200 F5:200 A5:400 G5:200 F5:200 G5:800"},

		// ---- games ----
		"mario": {"Super Mario Bros. theme", "complete",
			"E5:120 R:30 E5:120 R:150 E5:120 R:150 C5:120 E5:240 G5:240 R:240 G4:240 R:240 " +
				"C5:360 G4:360 E4:360 A4:240 B4:240 Bb4:120 A4:240 G4:160 E5:160 G5:160 A5:240 F5:120 G5:120 R:120 E5:240 C5:120 D5:120 B4:360"},
		"pacman": {"Pac-Man intro", "complete",
			"B4:120 B5:120 F#5:120 D#5:120 B5:60 F#5:180 D#5:240 C5:120 C6:120 G5:120 E5:120 C6:60 G5:180 E5:240 " +
				"B4:120 B5:120 F#5:120 D#5:120 B5:60 F#5:180 D#5:240 D#5:60 E5:60 F5:60 R:30 F5:60 F#5:60 G5:60 R:30 G5:60 G#5:60 A5:60 B5:240"},
		"ffvictory": {"Final Fantasy victory fanfare", "complete",
			"C5:120 R:30 C5:120 R:30 C5:120 R:30 C5:400 Ab4:400 Bb4:400 C5:250 Bb4:120 C5:800"},
		"mario1up":  {"Super Mario 1-Up", "alert", "E6:100 G6:100 E7:100 C7:100 D7:100 G7:300"},
		"mariocoin": {"Super Mario coin", "alert", "B5:80 E6:400"},
		"mariopowerup": {"Super Mario power-up", "alert",
			"C5:60 G4:60 C5:60 E5:60 G5:60 C6:60 G5:60 Ab4:60 C5:60 Eb5:60 Ab5:60 Eb5:60 Bb4:60 D5:60 F5:60 Bb5:60"},
		"mariodeath":  {"Super Mario death", "alert", "B4:150 F5:150 R:150 F5:150 R:30 F5:200 E5:200 D5:200 C5:150 E4:150 R:50 E4:150 C4:300"},
		"zeldasecret": {"Zelda secret", "alert", "G5:120 F#5:120 D#5:120 A4:120 G#4:120 E5:120 G#5:120 C6:300"},
		"zeldaitem":   {"Zelda item", "alert", "A5:150 B5:150 C6:150 D6:600"},
		"sonicring":   {"Sonic ring", "alert", "E6:80 B6:300"},

		// ---- classical and public domain ----
		"furelise": {"Für Elise", "complete",
			"E5:150 D#5:150 E5:150 D#5:150 E5:150 B4:150 D5:150 C5:150 A4:450 R:150 C4:150 E4:150 A4:150 B4:450 R:150 E4:150 G#4:150 B4:150 C5:450 R:150 " +
				"E4:150 E5:150 D#5:150 E5:150 D#5:150 E5:150 B4:150 D5:150 C5:150 A4:450 R:150 C4:150 E4:150 A4:150 B4:450 R:150 E4:150 C5:150 B4:150 A4:600"},
		"entertainer": {"The Entertainer", "complete",
			"D5:120 D#5:120 E5:120 C6:240 E5:120 C6:240 E5:120 C6:600 R:100 C6:120 D6:120 D#6:120 E6:120 C6:120 D6:120 E6:240 B5:120 D6:240 C6:600"},
		"mountainking": {"In the Hall of the Mountain King", "complete",
			"B4:150 C#5:150 D5:150 E5:150 F#5:150 D5:150 F#5:300 F5:150 C#5:150 F5:300 E5:150 C5:150 E5:300 " +
				"B4:150 C#5:150 D5:150 E5:150 F#5:150 D5:150 F#5:150 B5:150 A5:150 F#5:150 D5:150 F#5:150 A5:600"},
		"bluedanube": {"The Blue Danube", "complete",
			"D4:300 F#4:300 A4:300 A4:600 R:300 A5:300 A5:600 R:300 F#5:300 F#5:600 R:300 D4:300 F#4:300 A4:300 A4:600 R:300 A5:300 A5:600 R:300 G5:300 G5:600"},
		"nachtmusik": {"Eine kleine Nachtmusik", "complete",
			"G4:300 D4:150 G4:300 D4:150 G4:150 D4:150 G4:150 B4:150 D5:600 R:150 C5:300 A4:150 C5:300 A4:150 C5:150 A4:150 F#4:150 A4:150 D4:600"},
		"happybirthday": {"Happy Birthday", "complete",
			"G4:200 R:30 G4:200 A4:400 G4:400 C5:400 B4:800 G4:200 R:30 G4:200 A4:400 G4:400 D5:400 C5:800 G4:200 R:30 G4:200 G5:400 E5:400 C5:400 B4:400 A4:800"},
		"jinglebells": {"Jingle Bells", "complete",
			"E5:200 R:30 E5:200 R:30 E5:400 E5:200 R:30 E5:200 R:30 E5:400 E5:200 G5:200 C5:300 D5:100 E5:800 " +
				"F5:200 R:30 F5:200 R:30 F5:300 F5:100 F5:200 E5:200 R:30 E5:200 E5:100 R:30 E5:100 E5:200 D5:200 R:30 D5:200 E5:200 D5:400 G5:400"},
		"chopsticks": {"Chopsticks", "complete",
			"F4:150 G4:150 F4:150 G4:150 F4:150 G4:150 E4:150 G4:150 E4:150 G4:150 E4:150 G4:150 D4:150 B4:150 D4:150 B4:150 D4:150 B4:150 C4:150 C5:150 R:30 C5:150 R:30 C5:300"},
		"valkyries": {"Ride of the Valkyries (approx.)", "complete",
			"B4:120 D#5:360 B4:120 D#5:120 F#5:480 R:100 D#5:120 F#5:360 D#5:120 F#5:120 B5:480 R:100 F#5:120 B5:360 F#5:120 B5:120 D#6:720"},
		"taps": {"Taps", "complete",
			"G4:300 R:40 G4:150 C5:1000 R:100 G4:300 C5:150 E5:1000 R:100 G4:300 C5:150 E5:300 G4:300 C5:150 E5:300 G4:300 C5:150 E5:1000"},
		"reveille": {"Reveille", "complete",
			"G4:150 C5:150 E5:150 C5:150 G4:150 C5:150 E5:150 C5:150 G4:150 C5:150 E5:150 C5:150 G4:150 E5:150 C5:300 R:100 " +
				"G4:150 C5:150 E5:150 C5:150 G4:150 C5:150 E5:150 C5:150 G4:150 C5:150 E5:150 C5:150 G4:150 C5:150 E5:150 G5:300"},
		"caissons": {"The Army Goes Rolling Along (Caisson Song, approx.)", "complete",
			"C5:200 R:30 C5:200 R:30 C5:200 D5:200 R:30 D5:200 R:30 D5:200 E5:200 R:30 E5:200 F5:200 E5:200 D5:200 C5:400 R:150 " +
				"G4:200 R:30 G4:200 C5:200 R:30 C5:200 E5:200 R:30 E5:200 D5:200 C5:200 D5:700"},
		"battlehymn": {"Battle Hymn of the Republic (approx.)", "complete",
			"G5:450 E5:150 G5:300 R:30 G5:300 E5:300 C5:600 R:100 A4:150 C5:150 D5:450 C5:150 D5:300 R:30 D5:300 C5:300 A4:600 R:100 " +
				"A4:300 B4:300 C5:450 B4:150 A4:300 G4:900"},
		"anchorsaweigh": {"Anchors Aweigh (approx.)", "complete",
			"C5:300 E5:300 G5:900 R:100 A5:300 G5:300 E5:900 R:100 C5:300 E5:300 G5:600 C6:600 B5:300 A5:300 G5:900"},
		"starsandstripes": {"The Stars and Stripes Forever, trio (approx.)", "complete",
			"G4:600 E5:600 D5:300 C5:300 B4:300 C5:300 D5:600 R:100 B4:600 C5:300 D5:300 E5:300 D5:300 C5:300 B4:300 A4:900"},

		// ---- alerts: faults, starts, pauses ----
		"jaws":             {"Jaws", "alert", "E3:300 F3:300 E3:250 F3:250 E3:200 F3:200 E3:150 F3:150"},
		"twilightzone":     {"The Twilight Zone", "alert", "E5:150 F5:150 E5:150 C5:150 E5:150 F5:150 E5:150 C5:150 E5:150 F5:150 E5:150 C5:150"},
		"redalert":         {"Star Trek red alert", "alert", "A5:120 D6:120 A5:120 D6:120 A5:120 D6:120 A5:120 D6:120 A5:120 D6:120 A5:120 D6:120"},
		"communicator":     {"Star Trek communicator chirp", "alert", "C7:40 E7:40 G7:40 R:60 C7:40 E7:40 G7:40 R:60 C7:40 E7:40 G7:40 R:60 C7:40 E7:40 G7:40"},
		"transporter":      {"Star Trek transporter", "alert", "C6:60 E6:60 G6:60 C7:60 E7:60 G7:60 C6:60 E6:60 G6:60 C7:60 E7:60 G7:60 C6:60 E6:60 G6:60 C7:60 E7:60 G7:500"},
		"intelbong":        {"Intel bong", "alert", "Db5:200 R:30 Db5:200 Gb5:200 Db5:200 Ab5:500"},
		"nbcchimes":        {"NBC chimes", "alert", "G5:400 E6:400 C6:800"},
		"macstartup":       {"Mac startup chord (approx.)", "alert", "F#4:120 A#4:120 C#5:120 F#5:800"},
		"lawandorder":      {"Law & Order", "alert", "C4:250 R:60 C4:450"},
		"shaveandahaircut": {"Shave and a Haircut", "alert", "C5:250 G4:125 R:30 G4:125 A4:250 G4:250 R:250 B4:250 C5:250"},
		"westminster":      {"Westminster quarter chime", "alert", "E5:400 C5:400 D5:400 G4:800"},
		"toccata":          {"Toccata in D minor, opening", "alert", "A5:160 G5:160 A5:500 R:150 G5:100 F5:100 E5:100 D5:100 C#5:350 D5:500"},
		"uhoh":             {"Uh-oh", "alert", "G5:150 Eb5:350"},
		"ding":             {"Ding", "alert", "C7:120"},
		"tada":             {"Ta-da", "alert", "C5:120 G5:120 C6:400"},
		"warning":          {"Warning: three short", "alert", "A5:120 R:80 A5:120 R:80 A5:120"},
		"error":            {"Error: a tritone", "alert", "C5:200 F#4:400"},
		"attention":        {"Attention: rising arpeggio", "alert", "G5:100 C6:100 E6:100 G6:300"},
		"klaxon":           {"Klaxon", "alert", "D5:200 G#4:200 D5:200 G#4:200 D5:200 G#4:200"},

		// ---- fun ----
		"thx": {"Deep note (THX-style rise)", "fun",
			"G3:80 G#3:80 A3:80 A#3:80 B3:80 C4:80 C#4:80 D4:80 D#4:80 E4:80 F4:80 F#4:80 G4:80 G#4:80 A4:80 A#4:80 B4:80 C5:80 C#5:80 D5:80 D#5:80 E5:80 F5:80 F#5:80 G5:80 " +
				"G#5:80 A5:80 A#5:80 B5:80 C6:80 D6:80 E6:80 F#6:80 G6:2000"},
		"bumblebee": {"Flight of the Bumblebee (a run)", "fun",
			"E6:60 D#6:60 D6:60 C#6:60 C6:60 B5:60 A#5:60 A5:60 G#5:60 G5:60 F#5:60 F5:60 E5:60 D#5:60 D5:60 C#5:60 " +
				"D5:60 D#5:60 E5:60 F5:60 F#5:60 G5:60 G#5:60 A5:60 A#5:60 B5:60 C6:60 C#6:60 D6:60 D#6:60 E6:60 F6:60 E6:60 D#6:60 D6:60 C#6:60 C6:60 B5:60 A#5:60 A5:300"},
		"scale": {"Chromatic scale up and down", "fun",
			"C5:90 C#5:90 D5:90 D#5:90 E5:90 F5:90 F#5:90 G5:90 G#5:90 A5:90 A#5:90 B5:90 C6:180 B5:90 A#5:90 A5:90 G#5:90 G5:90 F#5:90 F5:90 E5:90 D#5:90 D5:90 C#5:90 C5:360"},
		"siren": {"Siren", "fun",
			"C5:60 D5:60 E5:60 F5:60 G5:60 A5:60 B5:60 C6:60 B5:60 A5:60 G5:60 F5:60 E5:60 D5:60 C5:60 D5:60 E5:60 F5:60 G5:60 A5:60 B5:60 C6:60 B5:60 A5:60 G5:60 F5:60 E5:60 D5:60 C5:60"},
	})
}
