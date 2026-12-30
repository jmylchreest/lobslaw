let audio: AudioContext | undefined;

export async function chime() {
  try {
    audio ||= new AudioContext();
    await audio.resume();
    for (const [i, pitch] of [485, 625].entries()) {
      const start = audio.currentTime + i * 0.11, tone = audio.createOscillator(), volume = audio.createGain();
      tone.frequency.value = pitch;
      volume.gain.setValueAtTime(0.035, start);
      volume.gain.exponentialRampToValueAtTime(0.0001, start + 0.2);
      tone.connect(volume);
      volume.connect(audio.destination);
      tone.start(start);
      tone.stop(start + 0.21);
    }
  } catch { /* This browser doesn't allow sound. */ }
}
