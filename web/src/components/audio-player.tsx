import { Pause, Play } from "lucide-react";
import { useEffect, useRef, useState } from "react";

import { t, useLocale } from "@/lib/i18n";

const BARS = 72;
const clock = (s: number) => `${Math.floor(s / 60)}:${String(Math.floor(s % 60)).padStart(2, "0")}`;

/** Loudness per bar, 0 to 1, from the decoded audio. */
export function loudness(samples: Float32Array, bars: number): number[] {
  const step = Math.max(1, Math.floor(samples.length / bars));
  const peaks = Array.from({ length: bars }, (_, b) => {
    let top = 0;
    for (let i = b * step; i < Math.min(samples.length, (b + 1) * step); i++) top = Math.max(top, Math.abs(samples[i] ?? 0));
    return top;
  });
  const loudest = Math.max(...peaks, 1e-6);
  return peaks.map((p) => p / loudest);
}

/** Plays a recording along its own waveform. */
export function AudioPlayer({ src, label, testId }: { src: string; label: string; testId?: string }) {
  useLocale();
  const audio = useRef<HTMLAudioElement>(null);
  const [playing, setPlaying] = useState(false);
  const [at, setAt] = useState(0);
  const [length, setLength] = useState(0);
  const [bars, setBars] = useState<number[]>(() => Array.from({ length: BARS }, () => 0.12));
  useEffect(() => {
    let gone = false;
    const ctx = new AudioContext();
    fetch(src)
      .then((r) => r.arrayBuffer())
      .then((b) => ctx.decodeAudioData(b))
      .then((d) => {
        if (!gone) setBars(loudness(d.getChannelData(0), BARS));
      })
      // A format the browser cannot decode still plays or fails in the audio element; the bars stay flat.
      .catch(() => undefined)
      .finally(() => void ctx.close());
    return () => {
      gone = true;
    };
  }, [src]);
  const share = length > 0 ? at / length : 0;
  return (
    <div className="player" data-testid={testId}>
      <audio
        ref={audio} src={src} preload="metadata"
        onPlay={() => setPlaying(true)} onPause={() => setPlaying(false)} onEnded={() => setPlaying(false)}
        onTimeUpdate={(e) => setAt(e.currentTarget.currentTime)}
        onLoadedMetadata={(e) => setLength(Number.isFinite(e.currentTarget.duration) ? e.currentTarget.duration : 0)}
      >
        <track kind="captions" label={label} />
      </audio>
      <button type="button" className="player-go" aria-label={playing ? t("Pause") : t("Play")} onClick={() => void (playing ? audio.current?.pause() : audio.current?.play())}>
        {playing ? <Pause /> : <Play />}
      </button>
      <div className="player-wave">
        {bars.map((v, i) => <i key={i} data-on={i / BARS < share || undefined} style={{ height: `${Math.max(8, v * 100)}%` }} />)}
        <input
          type="range" min={0} max={length || 1} step={0.1} value={at} aria-label={t("Seek in {name}", { name: label })} aria-valuetext={clock(at)}
          onChange={(e) => {
            const to = Number(e.target.value);
            setAt(to);
            if (audio.current) audio.current.currentTime = to;
          }}
        />
      </div>
      <span className="player-t">{clock(at)} / {clock(length)}</span>
    </div>
  );
}
