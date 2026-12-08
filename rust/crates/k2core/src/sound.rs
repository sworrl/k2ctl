use std::collections::BTreeMap;
use std::process::Command;
use std::sync::Mutex;
use std::time::Duration;

use anyhow::{bail, Result};
use rand::seq::SliceRandom;
use serde::Serialize;

use crate::config::SoundConfig;

#[derive(Debug, Clone, Copy, Serialize)]
pub struct TuneDef {
    pub title: &'static str,
    pub kind: &'static str,
    pub notes: &'static str,
}

#[derive(Debug, Clone, Copy, PartialEq)]
pub struct Note {
    pub hz: f64,
    pub ms: u64,
}

pub const BAND_LOW_HZ: f64 = 1800.0;
pub const BAND_HIGH_HZ: f64 = 4800.0;
pub const GPIO_PATH: &str = "/sys/class/gpio/gpio164/value";
pub const PWM_CHIP_PATH: &str = "/sys/class/pwm/pwmchip0";

static LAST_RANDOM: Mutex<Option<String>> = Mutex::new(None);
static TUNE_LOCK: Mutex<()> = Mutex::new(());

pub fn tunes() -> BTreeMap<&'static str, TuneDef> {
    let entries: &[(&str, TuneDef)] = &[
        ("done", TuneDef { title: "Done (ours)", kind: "alert", notes: "E6:90 G6:90 E7:90 C7:90 D7:90 G7:260" }),
        ("zarathustra", TuneDef { title: "Also sprach Zarathustra", kind: "complete", notes: "C5:650 G5:650 C6:650 E6:330 Eb6:900 R:250 C5:650 G5:650 C6:650 Eb6:330 E6:900" }),
        ("axelf", TuneDef { title: "Axel F", kind: "complete", notes: "F5:260 R:110 Ab5:260 F5:140 R:60 F5:140 Bb5:260 F5:260 Eb5:260 F5:260 R:110 C6:260 F5:140 R:60 F5:140 Db6:260 C6:260 Ab5:260 F5:260 C6:260 F6:260 F5:140 Eb5:140 R:60 Eb5:140 C5:260 G5:260 F5:560" }),
        ("boingo", TuneDef { title: "Dead Man's Party", kind: "complete", notes: "E5:150 E5:150 E5:150 D5:150 E5:300 G5:300 E5:150 D5:150 B4:300 R:150 E5:150 E5:150 E5:150 D5:150 E5:300 G5:300 A5:300 G5:150 E5:450" }),
        ("ode", TuneDef { title: "Ode to Joy", kind: "complete", notes: "E5:300 E5:300 F5:300 G5:300 G5:300 F5:300 E5:300 D5:300 C5:300 C5:300 D5:300 E5:300 E5:450 D5:150 D5:600" }),
        ("tetris", TuneDef { title: "Korobeiniki (Tetris)", kind: "complete", notes: "E6:300 B5:150 C6:150 D6:300 C6:150 B5:150 A5:300 A5:150 C6:150 E6:300 D6:150 C6:150 B5:450 C6:150 D6:300 E6:300 C6:300 A5:300 A5:450" }),
        ("granvals", TuneDef { title: "Gran Vals (the Nokia bars)", kind: "complete", notes: "E6:150 D6:150 F#5:300 G#5:300 C#6:150 B5:150 D5:300 E5:300 B5:150 A5:150 C#5:300 E5:300 A5:700" }),
        ("williamtell", TuneDef { title: "William Tell gallop", kind: "complete", notes: "E5:120 E5:120 E5:240 E5:120 E5:120 E5:240 E5:120 E5:120 E5:120 G5:120 G5:120 E5:120 E5:120 C5:120 C5:120 E5:240 E5:120 E5:120 E5:240 E5:120 E5:120 E5:240 E5:120 E5:120 E5:120 G5:120 G5:120 E5:120 E5:120 C5:120 C5:120 E5:400" }),
        ("charge", TuneDef { title: "Charge!", kind: "alert", notes: "G5:120 C6:120 E6:120 G6:330 E6:120 G6:600" }),
        ("encounters", TuneDef { title: "Close Encounters", kind: "alert", notes: "G5:400 A5:400 F5:400 F4:400 C5:900" }),
        ("wahwah", TuneDef { title: "Sad trombone", kind: "alert", notes: "Bb4:450 A4:450 Ab4:450 G4:900" }),
        ("takeonme", TuneDef { title: "Take On Me", kind: "complete", notes: "F#5:150 F#5:150 D5:150 B4:150 R:150 B4:150 R:150 E5:150 R:150 E5:150 R:150 E5:150 G#5:150 G#5:150 A5:150 B5:150 A5:150 A5:150 A5:150 E5:150 R:150 D5:150 R:150 F#5:150 R:150 F#5:150 R:150 F#5:150 E5:150 E5:150 F#5:150 E5:150" }),
        ("finalcountdown", TuneDef { title: "The Final Countdown", kind: "complete", notes: "C#6:150 B5:150 C#6:400 F#5:700 R:200 D6:150 C#6:150 D6:300 C#6:300 B5:500 R:200 D6:150 C#6:150 D6:400 F#5:700 R:200 B5:150 A5:150 B5:300 A5:300 G#5:300 B5:300 A5:700" }),
        ("eyeofthetiger", TuneDef { title: "Eye of the Tiger (approx.)", kind: "complete", notes: "C5:900 R:200 C5:200 Bb4:200 C5:600 R:250 C5:200 Bb4:200 C5:600 R:250 C5:200 Bb4:200 Ab4:600 R:100 Ab4:200 Bb4:200 C5:900" }),
        ("billiejean", TuneDef { title: "Billie Jean", kind: "complete", notes: "F#4:250 C#5:250 E5:250 F#5:250 E5:250 C#5:250 B4:250 C#5:250 F#4:250 C#5:250 E5:250 F#5:250 E5:250 C#5:250 B4:250 C#5:250 F#4:250 C#5:250 E5:250 F#5:250 E5:250 C#5:250 B4:250 C#5:250" }),
        ("nevergonna", TuneDef { title: "Never Gonna Give You Up", kind: "complete", notes: "F5:150 G5:150 Bb5:150 G5:150 D6:450 D6:450 C6:900 R:150 F5:150 G5:150 Bb5:150 G5:150 C6:450 C6:450 Bb5:450 A5:150 G5:300 R:150 F5:150 G5:150 Bb5:150 G5:150 Bb5:600 C6:300 A5:450 G5:150 F5:600" }),
        ("livinonaprayer", TuneDef { title: "Livin' on a Prayer (approx.)", kind: "complete", notes: "E5:400 E5:200 D5:200 E5:300 R:150 G5:500 R:150 G5:300 A5:300 G5:300 E5:300 R:200 E5:400 E5:200 D5:200 E5:300 R:150 G5:500 R:150 G5:300 A5:300 B5:900" }),
        ("knightrider", TuneDef { title: "Knight Rider (approx.)", kind: "complete", notes: "B4:160 R:40 B4:160 R:40 B4:160 D5:160 C#5:160 B4:160 R:40 B4:160 R:40 B4:160 A4:320 R:120 B4:160 R:40 B4:160 R:40 B4:160 D5:160 C#5:160 B4:160 R:40 B4:160 R:40 B4:160 E5:480" }),
        ("jump", TuneDef { title: "Jump (approx.)", kind: "complete", notes: "C5:250 F5:250 G5:250 C5:250 F5:250 G5:250 C5:250 F5:250 G5:250 A5:250 G5:250 F5:250 R:250 C5:250 F5:250 G5:250 C5:250 F5:250 G5:250 Bb5:250 A5:250 G5:250 F5:500" }),
        ("ghostbusters", TuneDef { title: "Ghostbusters (approx.)", kind: "complete", notes: "B4:200 B4:200 D5:200 B4:200 A4:200 B4:200 R:200 B4:200 B4:200 D5:200 B4:200 A4:200 G4:200 R:300 B4:200 B4:200 D5:200 B4:200 A4:200 B4:200 R:200 D5:200 D5:200 E5:200 D5:200 B4:400" }),
        ("africa", TuneDef { title: "Africa (approx.)", kind: "complete", notes: "C#5:300 B4:150 A4:150 B4:300 C#5:300 B4:300 A4:300 R:200 C#5:300 B4:150 A4:150 B4:300 A4:300 G#4:300 F#4:600" }),
        ("indianajones", TuneDef { title: "Raiders March", kind: "complete", notes: "E5:250 R:50 F5:150 G5:150 C6:900 R:100 D5:250 E5:150 F5:1100 R:100 G5:250 A5:150 B5:150 F6:900 R:100 A5:250 B5:150 C6:400 D6:400 E6:400" }),
        ("starwars", TuneDef { title: "Star Wars main theme", kind: "complete", notes: "G4:300 G4:300 G4:300 C5:1000 G5:1000 F5:150 E5:150 D5:150 C6:1000 G5:500 F5:150 E5:150 D5:150 C6:1000 G5:500 F5:150 E5:150 F5:150 D5:1000" }),
        ("imperial", TuneDef { title: "The Imperial March", kind: "complete", notes: "G4:500 G4:500 G4:500 Eb4:350 Bb4:150 G4:500 Eb4:350 Bb4:150 G4:1000 D5:500 D5:500 D5:500 Eb5:350 Bb4:150 Gb4:500 Eb4:350 Bb4:150 G4:1000" }),
        ("jurassicpark", TuneDef { title: "Jurassic Park theme", kind: "complete", notes: "Bb4:600 A4:300 Bb4:600 F4:600 Eb4:600 R:200 Bb4:600 A4:300 Bb4:600 F4:600 C5:600 D5:900" }),
        ("missionimpossible", TuneDef { title: "Mission: Impossible", kind: "complete", notes: "G4:300 R:150 G4:300 R:150 Bb4:150 C5:150 G4:300 R:150 G4:300 R:150 F4:150 F#4:150 G4:300 R:150 G4:300 R:150 Bb4:150 C5:150 G4:300 R:150 G4:300 R:150 F4:150 F#4:150 Bb5:150 G5:300 D5:600 Bb5:150 G5:300 C#5:600 Bb5:150 G5:300 C5:600 Bb4:150 C5:150" }),
        ("jamesbond", TuneDef { title: "James Bond theme (approx.)", kind: "complete", notes: "E4:150 F#4:150 R:30 F#4:150 R:30 F#4:150 F#4:300 E4:150 R:30 E4:150 R:30 E4:150 R:30 E4:150 G4:150 R:30 G4:150 R:30 G4:150 G4:300 F#4:150 R:30 F#4:150 R:30 F#4:150 E4:150 F#4:150 R:30 F#4:150 R:30 F#4:150 F#4:300 E4:150 R:30 E4:150 R:30 E4:150 R:30 E4:150 G4:150 R:30 G4:150 R:30 G4:150 G4:300 F#4:150 R:30 F#4:150 E4:150 D#5:600 D5:600" }),
        ("pinkpanther", TuneDef { title: "The Pink Panther", kind: "complete", notes: "C#5:150 D5:400 R:200 E5:150 F5:400 R:200 C#5:150 D5:150 E5:150 F5:150 B5:150 A5:150 D5:150 F5:150 A5:150 G#5:800 R:300 A4:150 Bb4:150 B4:150 C5:150 E5:150 D5:150 G4:150 B4:150 D5:150 C#5:800" }),
        ("xfiles", TuneDef { title: "The X-Files", kind: "complete", notes: "A4:400 E5:400 D5:400 E5:400 A5:400 E5:800 R:200 A4:400 E5:400 D5:400 E5:400 A5:400 E5:800" }),
        ("inspectorgadget", TuneDef { title: "Inspector Gadget", kind: "complete", notes: "D5:250 E5:250 F5:250 F#5:250 G5:500 R:150 A5:250 D6:750 R:150 D5:250 E5:250 F5:250 F#5:250 G5:500 R:150 C6:250 B5:750 R:150 D6:250 C6:250 B5:250 Bb5:250 A5:1000" }),
        ("tosfanfare", TuneDef { title: "Star Trek (original series) fanfare (approx.)", kind: "complete", notes: "B4:600 E5:900 R:100 D5:300 G5:1400 R:200 F#5:300 E5:300 B4:300 A5:1400" }),
        ("tngfanfare", TuneDef { title: "Star Trek: The Next Generation fanfare (approx.)", kind: "complete", notes: "D4:400 G4:400 C5:1000 R:100 B4:300 A4:300 G4:300 D5:1200 R:200 E5:300 D5:300 C5:300 G5:1400" }),
        ("jeopardy", TuneDef { title: "Jeopardy! think music", kind: "complete", notes: "C5:400 F5:400 C5:400 F4:400 C5:400 F5:400 C5:800 R:100 C5:400 F5:400 C5:400 F5:400 A5:300 G5:300 F5:300 E5:300 D5:300 C#5:300" }),
        ("simpsons", TuneDef { title: "The Simpsons", kind: "complete", notes: "C5:600 E5:400 F#5:400 A5:300 G5:600 E5:300 C5:300 A4:200 F#4:200 R:30 F#4:200 R:30 F#4:200 G4:600 R:200 F#4:200 R:30 F#4:200 R:30 F#4:200 G4:300 Bb4:300 B4:800" }),
        ("flintstones", TuneDef { title: "The Flintstones (approx.)", kind: "complete", notes: "G5:300 C5:200 R:30 C5:200 D5:200 G5:300 E5:300 C5:200 D5:200 C5:200 A4:200 D5:200 C5:400 R:200 G5:300 C5:200 R:30 C5:200 D5:200 G5:300 E5:300 C5:200 D5:200 C5:200 A4:200 G4:200 C5:600" }),
        ("scoobydoo", TuneDef { title: "Scooby-Doo, Where Are You! (approx.)", kind: "complete", notes: "G5:200 R:30 G5:200 E5:200 G5:200 R:120 G5:200 E5:200 D5:400 R:200 D5:200 E5:200 G5:200 A5:200 G5:200 E5:200 D5:200 C5:600" }),
        ("tmnt", TuneDef { title: "Teenage Mutant Ninja Turtles (approx.)", kind: "complete", notes: "A4:180 R:30 A4:180 R:30 A4:180 R:30 A4:180 C5:180 R:30 C5:180 B4:180 A4:180 R:200 A4:180 R:30 A4:180 R:30 A4:180 R:30 A4:180 C5:180 R:30 C5:180 B4:180 A4:180 R:200 E5:180 R:30 E5:180 D5:180 C5:180 D5:180 R:30 D5:180 C5:180 A4:500" }),
        ("ducktales", TuneDef { title: "DuckTales (approx.)", kind: "complete", notes: "D5:200 E5:200 F5:200 A5:400 G5:200 F5:200 E5:200 D5:400 R:200 D5:200 E5:200 F5:200 A5:400 G5:200 F5:200 G5:800" }),
        ("mario", TuneDef { title: "Super Mario Bros. theme", kind: "complete", notes: "E5:120 R:30 E5:120 R:150 E5:120 R:150 C5:120 E5:240 G5:240 R:240 G4:240 R:240 C5:360 G4:360 E4:360 A4:240 B4:240 Bb4:120 A4:240 G4:160 E5:160 G5:160 A5:240 F5:120 G5:120 R:120 E5:240 C5:120 D5:120 B4:360" }),
        ("pacman", TuneDef { title: "Pac-Man intro", kind: "complete", notes: "B4:120 B5:120 F#5:120 D#5:120 B5:60 F#5:180 D#5:240 C5:120 C6:120 G5:120 E5:120 C6:60 G5:180 E5:240 B4:120 B5:120 F#5:120 D#5:120 B5:60 F#5:180 D#5:240 D#5:60 E5:60 F5:60 R:30 F5:60 F#5:60 G5:60 R:30 G5:60 G#5:60 A5:60 B5:240" }),
        ("ffvictory", TuneDef { title: "Final Fantasy victory fanfare", kind: "complete", notes: "C5:120 R:30 C5:120 R:30 C5:120 R:30 C5:400 Ab4:400 Bb4:400 C5:250 Bb4:120 C5:800" }),
        ("mario1up", TuneDef { title: "Super Mario 1-Up", kind: "alert", notes: "E6:100 G6:100 E7:100 C7:100 D7:100 G7:300" }),
        ("mariocoin", TuneDef { title: "Super Mario coin", kind: "alert", notes: "B5:80 E6:400" }),
        ("mariopowerup", TuneDef { title: "Super Mario power-up", kind: "alert", notes: "C5:60 G4:60 C5:60 E5:60 G5:60 C6:60 G5:60 Ab4:60 C5:60 Eb5:60 Ab5:60 Eb5:60 Bb4:60 D5:60 F5:60 Bb5:60" }),
        ("mariodeath", TuneDef { title: "Super Mario death", kind: "alert", notes: "B4:150 F5:150 R:150 F5:150 R:30 F5:200 E5:200 D5:200 C5:150 E4:150 R:50 E4:150 C4:300" }),
        ("zeldasecret", TuneDef { title: "Zelda secret", kind: "alert", notes: "G5:120 F#5:120 D#5:120 A4:120 G#4:120 E5:120 G#5:120 C6:300" }),
        ("zeldaitem", TuneDef { title: "Zelda item", kind: "alert", notes: "A5:150 B5:150 C6:150 D6:600" }),
        ("sonicring", TuneDef { title: "Sonic ring", kind: "alert", notes: "E6:80 B6:300" }),
        ("furelise", TuneDef { title: "Fur Elise", kind: "complete", notes: "E5:150 D#5:150 E5:150 D#5:150 E5:150 B4:150 D5:150 C5:150 A4:450 R:150 C4:150 E4:150 A4:150 B4:450 R:150 E4:150 G#4:150 B4:150 C5:450 R:150 E4:150 E5:150 D#5:150 E5:150 D#5:150 E5:150 B4:150 D5:150 C5:150 A4:450 R:150 C4:150 E4:150 A4:150 B4:450 R:150 E4:150 C5:150 B4:150 A4:600" }),
        ("entertainer", TuneDef { title: "The Entertainer", kind: "complete", notes: "D5:120 D#5:120 E5:120 C6:240 E5:120 C6:240 E5:120 C6:600 R:100 C6:120 D6:120 D#6:120 E6:120 C6:120 D6:120 E6:240 B5:120 D6:240 C6:600" }),
        ("mountainking", TuneDef { title: "In the Hall of the Mountain King", kind: "complete", notes: "B4:150 C#5:150 D5:150 E5:150 F#5:150 D5:150 F#5:300 F5:150 C#5:150 F5:300 E5:150 C5:150 E5:300 B4:150 C#5:150 D5:150 E5:150 F#5:150 D5:150 F#5:150 B5:150 A5:150 F#5:150 D5:150 F#5:150 A5:600" }),
        ("bluedanube", TuneDef { title: "The Blue Danube", kind: "complete", notes: "D4:300 F#4:300 A4:300 A4:600 R:300 A5:300 A5:600 R:300 F#5:300 F#5:600 R:300 D4:300 F#4:300 A4:300 A4:600 R:300 A5:300 A5:600 R:300 G5:300 G5:600" }),
        ("nachtmusik", TuneDef { title: "Eine kleine Nachtmusik", kind: "complete", notes: "G4:300 D4:150 G4:300 D4:150 G4:150 D4:150 G4:150 B4:150 D5:600 R:150 C5:300 A4:150 C5:300 A4:150 C5:150 A4:150 F#4:150 A4:150 D4:600" }),
        ("happybirthday", TuneDef { title: "Happy Birthday", kind: "complete", notes: "G4:200 R:30 G4:200 A4:400 G4:400 C5:400 B4:800 G4:200 R:30 G4:200 A4:400 G4:400 D5:400 C5:800 G4:200 R:30 G4:200 G5:400 E5:400 C5:400 B4:400 A4:800" }),
        ("jinglebells", TuneDef { title: "Jingle Bells", kind: "complete", notes: "E5:200 R:30 E5:200 R:30 E5:400 E5:200 R:30 E5:200 R:30 E5:400 E5:200 G5:200 C5:300 D5:100 E5:800 F5:200 R:30 F5:200 R:30 F5:300 F5:100 F5:200 E5:200 R:30 E5:200 E5:100 R:30 E5:100 E5:200 D5:200 R:30 D5:200 E5:200 D5:400 G5:400" }),
        ("chopsticks", TuneDef { title: "Chopsticks", kind: "complete", notes: "F4:150 G4:150 F4:150 G4:150 F4:150 G4:150 E4:150 G4:150 E4:150 G4:150 E4:150 G4:150 D4:150 B4:150 D4:150 B4:150 D4:150 B4:150 C4:150 C5:150 R:30 C5:150 R:30 C5:300" }),
        ("valkyries", TuneDef { title: "Ride of the Valkyries (approx.)", kind: "complete", notes: "B4:120 D#5:360 B4:120 D#5:120 F#5:480 R:100 D#5:120 F#5:360 D#5:120 F#5:120 B5:480 R:100 F#5:120 B5:360 F#5:120 B5:120 D#6:720" }),
        ("taps", TuneDef { title: "Taps", kind: "complete", notes: "G4:300 R:40 G4:150 C5:1000 R:100 G4:300 C5:150 E5:1000 R:100 G4:300 C5:150 E5:300 G4:300 C5:150 E5:300 G4:300 C5:150 E5:1000" }),
        ("reveille", TuneDef { title: "Reveille", kind: "complete", notes: "G4:150 C5:150 E5:150 C5:150 G4:150 C5:150 E5:150 C5:150 G4:150 C5:150 E5:150 C5:150 G4:150 E5:150 C5:300 R:100 G4:150 C5:150 E5:150 C5:150 G4:150 C5:150 E5:150 C5:150 G4:150 C5:150 E5:150 C5:150 G4:150 C5:150 E5:150 G5:300" }),
        ("caissons", TuneDef { title: "The Army Goes Rolling Along (Caisson Song, approx.)", kind: "complete", notes: "C5:200 R:30 C5:200 R:30 C5:200 D5:200 R:30 D5:200 R:30 D5:200 E5:200 R:30 E5:200 F5:200 E5:200 D5:200 C5:400 R:150 G4:200 R:30 G4:200 C5:200 R:30 C5:200 E5:200 R:30 E5:200 D5:200 C5:200 D5:700" }),
        ("battlehymn", TuneDef { title: "Battle Hymn of the Republic (approx.)", kind: "complete", notes: "G5:450 E5:150 G5:300 R:30 G5:300 E5:300 C5:600 R:100 A4:150 C5:150 D5:450 C5:150 D5:300 R:30 D5:300 C5:300 A4:600 R:100 A4:300 B4:300 C5:450 B4:150 A4:300 G4:900" }),
        ("anchorsaweigh", TuneDef { title: "Anchors Aweigh (approx.)", kind: "complete", notes: "C5:300 E5:300 G5:900 R:100 A5:300 G5:300 E5:900 R:100 C5:300 E5:300 G5:600 C6:600 B5:300 A5:300 G5:900" }),
        ("starsandstripes", TuneDef { title: "The Stars and Stripes Forever, trio (approx.)", kind: "complete", notes: "G4:600 E5:600 D5:300 C5:300 B4:300 C5:300 D5:600 R:100 B4:600 C5:300 D5:300 E5:300 D5:300 C5:300 B4:300 A4:900" }),
        ("jaws", TuneDef { title: "Jaws", kind: "alert", notes: "E3:300 F3:300 E3:250 F3:250 E3:200 F3:200 E3:150 F3:150" }),
        ("twilightzone", TuneDef { title: "The Twilight Zone", kind: "alert", notes: "E5:150 F5:150 E5:150 C5:150 E5:150 F5:150 E5:150 C5:150 E5:150 F5:150 E5:150 C5:150" }),
        ("redalert", TuneDef { title: "Star Trek red alert", kind: "alert", notes: "A5:120 D6:120 A5:120 D6:120 A5:120 D6:120 A5:120 D6:120 A5:120 D6:120 A5:120 D6:120" }),
        ("communicator", TuneDef { title: "Star Trek communicator chirp", kind: "alert", notes: "C7:40 E7:40 G7:40 R:60 C7:40 E7:40 G7:40 R:60 C7:40 E7:40 G7:40 R:60 C7:40 E7:40 G7:40" }),
        ("transporter", TuneDef { title: "Star Trek transporter", kind: "alert", notes: "C6:60 E6:60 G6:60 C7:60 E7:60 G7:60 C6:60 E6:60 G6:60 C7:60 E7:60 G7:60 C6:60 E6:60 G6:60 C7:60 E7:60 G7:500" }),
        ("intelbong", TuneDef { title: "Intel bong", kind: "alert", notes: "Db5:200 R:30 Db5:200 Gb5:200 Db5:200 Ab5:500" }),
        ("nbcchimes", TuneDef { title: "NBC chimes", kind: "alert", notes: "G5:400 E6:400 C6:800" }),
        ("macstartup", TuneDef { title: "Mac startup chord (approx.)", kind: "alert", notes: "F#4:120 A#4:120 C#5:120 F#5:800" }),
        ("lawandorder", TuneDef { title: "Law & Order", kind: "alert", notes: "C4:250 R:60 C4:450" }),
        ("shaveandahaircut", TuneDef { title: "Shave and a Haircut", kind: "alert", notes: "C5:250 G4:125 R:30 G4:125 A4:250 G4:250 R:250 B4:250 C5:250" }),
        ("westminster", TuneDef { title: "Westminster quarter chime", kind: "alert", notes: "E5:400 C5:400 D5:400 G4:800" }),
        ("toccata", TuneDef { title: "Toccata in D minor, opening", kind: "alert", notes: "A5:160 G5:160 A5:500 R:150 G5:100 F5:100 E5:100 D5:100 C#5:350 D5:500" }),
        ("uhoh", TuneDef { title: "Uh-oh", kind: "alert", notes: "G5:150 Eb5:350" }),
        ("ding", TuneDef { title: "Ding", kind: "alert", notes: "C7:120" }),
        ("tada", TuneDef { title: "Ta-da", kind: "alert", notes: "C5:120 G5:120 C6:400" }),
        ("warning", TuneDef { title: "Warning: three short", kind: "alert", notes: "A5:120 R:80 A5:120 R:80 A5:120" }),
        ("error", TuneDef { title: "Error: a tritone", kind: "alert", notes: "C5:200 F#4:400" }),
        ("attention", TuneDef { title: "Attention: rising arpeggio", kind: "alert", notes: "G5:100 C6:100 E6:100 G6:300" }),
        ("klaxon", TuneDef { title: "Klaxon", kind: "alert", notes: "D5:200 G#4:200 D5:200 G#4:200 D5:200 G#4:200" }),
        ("thx", TuneDef { title: "Deep note (THX-style rise)", kind: "fun", notes: "G3:80 G#3:80 A3:80 A#3:80 B3:80 C4:80 C#4:80 D4:80 D#4:80 E4:80 F4:80 F#4:80 G4:80 G#4:80 A4:80 A#4:80 B4:80 C5:80 C#5:80 D5:80 D#5:80 E5:80 F5:80 F#5:80 G5:80 G#5:80 A5:80 A#5:80 B5:80 C6:80 D6:80 E6:80 F#6:80 G6:2000" }),
        ("bumblebee", TuneDef { title: "Flight of the Bumblebee (a run)", kind: "fun", notes: "E6:60 D#6:60 D6:60 C#6:60 C6:60 B5:60 A#5:60 A5:60 G#5:60 G5:60 F#5:60 F5:60 E5:60 D#5:60 D5:60 C#5:60 D5:60 D#5:60 E5:60 F5:60 F#5:60 G5:60 G#5:60 A5:60 A#5:60 B5:60 C6:60 C#6:60 D6:60 D#6:60 E6:60 F6:60 E6:60 D#6:60 D6:60 C#6:60 C6:60 B5:60 A#5:60 A5:300" }),
        ("scale", TuneDef { title: "Chromatic scale up and down", kind: "fun", notes: "C5:90 C#5:90 D5:90 D#5:90 E5:90 F5:90 F#5:90 G5:90 G#5:90 A5:90 A#5:90 B5:90 C6:180 B5:90 A#5:90 A5:90 G#5:90 G5:90 F#5:90 F5:90 E5:90 D#5:90 D5:90 C#5:90 C5:360" }),
        ("siren", TuneDef { title: "Siren", kind: "fun", notes: "C5:60 D5:60 E5:60 F5:60 G5:60 A5:60 B5:60 C6:60 B5:60 A5:60 G5:60 F5:60 E5:60 D5:60 C5:60 D5:60 E5:60 F5:60 G5:60 A5:60 B5:60 C6:60 B5:60 A5:60 G5:60 F5:60 E5:60 D5:60 C5:60" }),
    ];
    entries.iter().copied().collect()
}

pub fn tune_names(kind: &str) -> Vec<&'static str> {
    tunes()
        .into_iter()
        .filter(|(_, def)| kind.is_empty() || def.kind == kind)
        .map(|(k, _)| k)
        .collect()
}

pub fn pick(tune: &str) -> String {
    let t = tune.trim().to_ascii_lowercase();
    if t == "random" || t.starts_with("random:") {
        let kind = t.strip_prefix("random:").unwrap_or("complete");
        let mut names = tune_names(kind);
        if names.is_empty() {
            names = tune_names("");
        }
        if names.is_empty() {
            return tune.to_string();
        }
        let mut rng = rand::thread_rng();
        let mut g = LAST_RANDOM.lock().unwrap();
        let mut choice = *names.choose(&mut rng).unwrap();
        if names.len() > 1 {
            while g.as_deref() == Some(choice) {
                choice = *names.choose(&mut rng).unwrap();
            }
        }
        *g = Some(choice.to_string());
        return choice.to_string();
    }
    tune.to_string()
}

pub fn resolve(tune: &str) -> String {
    let picked = pick(tune);
    let key = picked.trim().to_ascii_lowercase();
    if let Some(def) = tunes().get(key.as_str()) {
        def.notes.to_string()
    } else {
        picked
    }
}

pub fn parse_tune(raw: &str) -> Result<Vec<Note>> {
    let resolved = resolve(raw);
    let mut out = Vec::new();
    let mut total_ms: u64 = 0;

    for tok in resolved.split_whitespace() {
        let Some((name, ms_str)) = tok.split_once(':') else {
            bail!("tune: {tok:?} wants NAME:MS");
        };
        let ms: u64 = ms_str
            .parse()
            .ok()
            .filter(|&m| (10..=4000).contains(&m))
            .ok_or_else(|| anyhow::anyhow!("tune: {tok:?}: length must be 10..4000 ms"))?;
        let up = name.to_ascii_uppercase();
        let hz = if up == "R" {
            0.0
        } else {
            let mut chars = up.chars();
            let base = match chars.next() {
                Some('C') => 0i32,
                Some('D') => 2,
                Some('E') => 4,
                Some('F') => 5,
                Some('G') => 7,
                Some('A') => 9,
                Some('B') => 11,
                _ => bail!("tune: {tok:?}: unknown note"),
            };
            let rest = chars.as_str();
            let (semi, oct_str) = if let Some(s) = rest.strip_prefix('#') {
                (base + 1, s)
            } else if let Some(s) = rest.strip_prefix('B') {
                if s.is_empty() {
                    bail!("tune: {tok:?}: octave must be 0..8");
                }
                (base - 1, s)
            } else {
                (base, rest)
            };
            let oct: i32 = oct_str
                .parse()
                .ok()
                .filter(|&o| (0..=8).contains(&o))
                .ok_or_else(|| anyhow::anyhow!("tune: {tok:?}: octave must be 0..8"))?;
            let midi = (oct + 1) * 12 + semi;
            440.0 * 2.0f64.powf((midi - 69) as f64 / 12.0)
        };
        total_ms += ms;
        if total_ms > 10000 {
            bail!("tune: longer than 10 s");
        }
        out.push(Note { hz, ms });
    }
    if out.is_empty() {
        bail!("tune: empty");
    }
    Ok(out)
}

pub fn shift_notes(notes: &[Note], semi_str: &str) -> Vec<Note> {
    let t = semi_str.trim();
    if t.is_empty() {
        return notes.to_vec();
    }
    let factor = if t.eq_ignore_ascii_case("auto") {
        let mut log_sum = 0.0;
        let mut count = 0;
        for n in notes {
            if n.hz > 0.0 {
                log_sum += n.hz.ln();
                count += 1;
            }
        }
        if count == 0 {
            return notes.to_vec();
        }
        let mid = (log_sum / count as f64).exp();
        let target = (BAND_LOW_HZ * BAND_HIGH_HZ).sqrt();
        let oct = ((target / mid).log2()).round();
        2.0f64.powf(oct)
    } else if let Ok(semi) = t.trim_start_matches('+').parse::<f64>() {
        2.0f64.powf(semi / 12.0)
    } else {
        1.0
    };

    notes
        .iter()
        .map(|&n| Note {
            hz: if n.hz > 0.0 { n.hz * factor } else { 0.0 },
            ms: n.ms,
        })
        .collect()
}

pub fn play_tune(cfg: &SoundConfig, tune: &str) -> Result<()> {
    if !cfg.enabled {
        return Ok(());
    }
    let parsed = parse_tune(tune)?;
    let shifted = shift_notes(&parsed, &cfg.tune_shift);
    let tempo = if cfg.tune_tempo > 0.25 && cfg.tune_tempo < 4.0 {
        cfg.tune_tempo
    } else {
        1.0
    };
    let vol = (cfg.tune_volume.clamp(1, 50)) as f64 / 100.0;
    let _guard = TUNE_LOCK.lock().unwrap();

    if play_pwm(&shifted, tempo, vol).is_ok() {
        return Ok(());
    }
    play_gpio(&shifted, tempo)
}

fn play_pwm(notes: &[Note], tempo: f64, vol: f64) -> Result<()> {
    let pwm_dir = format!("{PWM_CHIP_PATH}/pwm6");
    if !std::path::Path::new(PWM_CHIP_PATH).exists() {
        bail!("pwmchip0 missing");
    }
    if !std::path::Path::new(&pwm_dir).exists() {
        let _ = std::fs::write(format!("{PWM_CHIP_PATH}/export"), "6");
    }
    if !std::path::Path::new(&pwm_dir).exists() {
        bail!("pwm6 unavailable");
    }
    let period_path = format!("{pwm_dir}/period");
    let duty_path = format!("{pwm_dir}/duty_cycle");
    let enable_path = format!("{pwm_dir}/enable");

    for n in notes {
        let dur_ms = ((n.ms as f64 / tempo).round() as u64).max(10);
        if n.hz <= 0.0 {
            let _ = std::fs::write(&enable_path, "0");
            std::thread::sleep(Duration::from_millis(dur_ms));
            continue;
        }
        let period_ns = (1_000_000_000.0 / n.hz).round() as u64;
        let duty_ns = ((period_ns as f64) * vol).round() as u64;
        let _ = std::fs::write(&enable_path, "0");
        std::fs::write(&period_path, period_ns.to_string())?;
        std::fs::write(&duty_path, duty_ns.to_string())?;
        std::fs::write(&enable_path, "1")?;
        std::thread::sleep(Duration::from_millis(dur_ms));
    }
    let _ = std::fs::write(&enable_path, "0");
    Ok(())
}

fn play_gpio(notes: &[Note], tempo: f64) -> Result<()> {
    if !std::path::Path::new(GPIO_PATH).exists() {
        bail!("gpio164 missing");
    }
    for n in notes {
        let dur = Duration::from_millis(((n.ms as f64 / tempo).round() as u64).max(10));
        if n.hz <= 0.0 {
            let _ = std::fs::write(GPIO_PATH, "0");
            std::thread::sleep(dur);
            continue;
        }
        let half = Duration::from_secs_f64(0.5 / n.hz);
        let deadline = std::time::Instant::now() + dur;
        while std::time::Instant::now() < deadline {
            let _ = std::fs::write(GPIO_PATH, "1");
            std::thread::sleep(half);
            let _ = std::fs::write(GPIO_PATH, "0");
            std::thread::sleep(half);
        }
    }
    let _ = std::fs::write(GPIO_PATH, "0");
    Ok(())
}

pub fn beep(cfg: &SoundConfig, seconds: f64) -> Result<()> {
    if !cfg.enabled {
        return Ok(());
    }
    let secs = seconds.clamp(0.02, 5.0);
    if !cfg.beep_script.is_empty() && std::path::Path::new(&cfg.beep_script).exists() {
        let out = Command::new(&cfg.beep_script)
            .arg(format!("{secs:.2}"))
            .output()?;
        if out.status.success() {
            return Ok(());
        }
    }
    let ms = ((secs * 1000.0).round() as u64).clamp(20, 4000);
    play_tune(cfg, &format!("C6:{ms}"))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parse_preset_and_notes() {
        let notes = parse_tune("done").unwrap();
        assert_eq!(notes.len(), 6);
        assert!(parse_tune("C5:200 R:50 G#5:200").is_ok());
        assert!(parse_tune("not_a_tune").is_err());
    }
}
