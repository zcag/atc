"""Streaming TTS over HTTP for talk.py: POST /v1/audio/speech {"input", "voice", "engine", "sample_rate"} answers with
s16le mono PCM at sample_rate (default 16 kHz; the phone line takes 16 kHz, atc's app line 24 kHz, Higgs' own rate),
chunked as the engine produces it, so the first audio leaves before the sentence is done.

  <engine venv>/bin/python ttsd.py --engine pocket[,higgs,...] [--port 8811]

Engines: pocket (Turkish, CPU, pocket-tts-turkish), pocket-en (English, CPU, Kyutai's pocket-tts), kokoro (English, CPU,
kokoro-onnx), piper (English, CPU, piper-tts), ahenk (Turkish, CPU, Ahenk Cep, one designed voice; it renders whole texts,
so a long one goes a sentence at a time and the first audio leaves after its first sentence), higgs (Higgs TTS 3 on the GPU, served by delta-higgs / audio.cpp on :8841,
voice = a cloned reference in its voice_dir; it speaks whatever language the text is in, and voices named en_* are the
English ones), remote (any server with OpenAI's POST /v1/audio/speech and raw PCM: TTS_REMOTE_URL, and TTS_REMOTE_MODEL,
TTS_REMOTE_VOICE, TTS_REMOTE_RATE, TTS_REMOTE_KEY), elevenlabs (ElevenLabs' streaming endpoint: TTS_ELEVEN_KEY_FILE or
TTS_ELEVEN_KEY, TTS_ELEVEN_MODEL, TTS_ELEVEN_VOICES as "name=voice_id ..."; it costs credits per character). fetch.py installs what each needs into the venv this runs from.
A server sometimes never ends a line (Higgs ran on for 72 s of near-silence after an 8 s sentence), so what comes from one
stops after 1.5 s of near-silence, and in any case at 0.2 s per character plus 2 s, about three times normal speech. A
server that is down doesn't stop this process: requests get no audio until it is back.
Several engines can share one process; a request picks one with "engine", else the first.
GET /v1/voices lists the voices of the engines that have a catalog.

A voice named in persons.json is the same voice on every engine: the table there says what it is on each, an engine's own
name or a file in voices/ beside this one. A voice can choose its engine: when the table has nothing for the one asked for, it
takes one it does list that speaks the same language and is loaded, and otherwise it is the default of the one asked for.

It also answers atc's voice picker (ATC_CALL_VOICES): GET /api/voices lists each language's voices with the pick, POST
/api/voices {"lang", "voice"} picks one into voice.json, which the talker reads before each reply, and GET
/api/voices/sample?lang&voice&text renders a wav once and keeps it, answering 409 for a new one while a call is on.

With the elevenlabs engine a voice can also be any ElevenLabs voice id, on every language and whatever engine is asked for.
POST /api/voices {"lang", "voice", "with"} says one short word with it first, which adds a library voice to the account and
refuses an id or request field that can't speak, and GET /api/voices/find?lang&q&gender&age&accent&style&use_cases&sort
searches the account's own voices and the library.

TTS_FALLBACK names an engine that speaks a text when the asked one fails before its first audio (see speak()); the
response's x-engine header says which one spoke, so a client caching a line can tell a stand-in from the real voice.

One request is synthesised at a time.
"""
import argparse, asyncio, hashlib, http.client, json, os, re, sys, threading, time, urllib.error, urllib.parse, urllib.request, wave
import numpy as np
import soxr
from aiohttp import web
import eleven


HIGGS = os.environ.get("HIGGS_URL", "http://127.0.0.1:8841/v1/audio/speech")
HIGGS_VOICES = os.path.expanduser(os.environ.get("HIGGS_VOICES") or "~/.local/share/atc/voice/audiocpp/voices")
MODELS = os.path.expanduser(os.environ.get("TALK_MODELS") or "~/.cache/atc/voice")
STATE = os.path.expanduser(os.environ.get("TALK_STATE") or "~/.local/state/atc/voice")
HERE = os.path.dirname(os.path.abspath(__file__))
LANGS = [os.environ.get("TALK_LANG") or "en", *(os.environ.get("TALK_ALSO") or "").split()]
SAMPLE_RATE = 24000
SPEAKS = {"pocket-en": "en", "kokoro": "en", "piper": "en", "pocket": "tr", "ahenk": "tr"}
AHENK_REPO, AHENK_REVISION = "ozgurguler/ahenk-cep-tr", "345c4cbb934815fa96ffd0d5061fd913237544bc"
DOWN = {}
SENTENCE_END = re.compile(r"(?<=[.!?…])\s+")
POCKET_EN_VOICES = "alba", "anna", "azelma", "charles", "cosette", "eponine", "fantine", "george", "javert", "jean", "marius", "paul", "vera"
with open(f"{HERE}/persons.json", encoding="utf-8") as f:
    SHIPPED = json.load(f)["voices"]


def s16(a):
    return (np.clip(a, -1, 1) * 32767).astype("<i2").tobytes()


def native(rate, warm="Hello, how are you?"):
    def mark(gen):
        gen.rate, gen.warm = rate, warm
        return gen
    return mark


def engine(name, threads):
    """A generator of float32 chunks at the engine's own rate (gen.rate) for (text, voice)."""
    if name == "higgs":
        def voices():
            try:
                return [line.split("|")[0] for line in open(f"{HIGGS_VOICES}/prompt_text") if "|" in line]
            except OSError:
                return server_voices(HIGGS)
        return speech_server(HIGGS, 24000, {"model": "higgs", "seed": 0}, {}, voices, "Merhaba, nasılsın?")
    if name == "remote":
        url = os.environ.get("TTS_REMOTE_URL")
        if not url:
            raise SystemExit("the remote engine needs TTS_REMOTE_URL")
        key = os.environ.get("TTS_REMOTE_KEY")
        picked = os.environ.get("TTS_REMOTE_VOICE")
        return speech_server(url, int(os.environ.get("TTS_REMOTE_RATE") or 24000), {"model": os.environ.get("TTS_REMOTE_MODEL") or "tts-1"},
                             {"authorization": f"Bearer {key}"} if key else {}, lambda: [picked] if picked else server_voices(url, key))
    if name == "elevenlabs":
        return elevenlabs()
    if name == "kokoro":
        from kokoro_onnx import Kokoro
        os.environ["ONNX_NUM_THREADS"] = str(threads)
        tts = Kokoro(f"{MODELS}/kokoro/kokoro-v1.0.int8.onnx", f"{MODELS}/kokoro/voices-v1.0.bin")
        gen = native(24000)(lambda text, voice: kokoro_stream(tts, text, voice or "af_heart"))
        gen.voices = tts.get_voices
        return gen
    if name == "piper":
        from piper import PiperVoice
        tts = PiperVoice.load(f"{MODELS}/piper/en_US-amy-medium.onnx")
        gen = native(tts.config.sample_rate)(lambda text, voice: (c.audio_float_array for c in tts.synthesize(text)))
        gen.voices = lambda: ["amy"]
        return gen
    import torch
    torch.set_num_threads(threads)
    if name == "pocket-en":
        from pocket_tts import TTSModel
        tts, states = TTSModel.load_model(), {}

        def state(voice):
            if voice not in states:
                try:
                    states[voice] = tts.get_state_for_audio_prompt(voice)
                except Exception as e:  # a recording needs Kyutai's gated weights; a call must still be heard
                    if voice == "alba":
                        raise
                    print(f"voice {voice} did not load, so this speaks as alba: {e}", flush=True)
                    states[voice] = state("alba")
            return states[voice]

        def gen(text, voice):
            return (c.numpy() for c in tts.generate_audio_stream(state(voice or "alba"), text))
        gen.voices = lambda: list(POCKET_EN_VOICES)
        return native(tts.sample_rate)(gen)
    if name == "pocket":
        from pocket_tts_turkish import TurkishTTS
        tts = TurkishTTS.from_pretrained(device="cpu")

        def gen(text, voice):
            if voice and os.path.isfile(voice):
                name = os.path.basename(voice)
                voice = name if name in tts.voices else tts.voice_from_file(voice, name=name)
            return tts.stream(text, voice=voice or "female_2")
        gen.voices = lambda: tts.voices
        return native(tts.sample_rate, "Merhaba, nasılsın?")(gen)
    if name == "ahenk":
        from huggingface_hub import snapshot_download
        folder = snapshot_download(AHENK_REPO, revision=AHENK_REVISION, allow_patterns=["student.pt", "decoder.pt", "ahenk_cep.py"])
        sys.path.insert(0, folder)
        from ahenk_cep import AhenkCep, SAMPLE_RATE
        tts = AhenkCep(f"{folder}/student.pt", f"{folder}/decoder.pt")

        def gen(text, voice):
            return (tts.say(s)[0] for s in SENTENCE_END.split(text.strip()) if s)
        gen.voices = lambda: ["cep"]
        return native(SAMPLE_RATE, "Merhaba, nasılsın?")(gen)
    raise SystemExit(f"unknown engine {name}")


def speech_url(url):
    return url.rstrip("/").removesuffix("/v1/audio/speech") + "/v1/audio/speech"


def server_voices(url, key=None):
    """What the server says it has, for the servers that say: audio.cpp and Kokoro-FastAPI do, OpenAI doesn't."""
    req = urllib.request.Request(speech_url(url).removesuffix("/speech") + "/voices", headers={"authorization": f"Bearer {key}"} if key else {})
    try:
        with urllib.request.urlopen(req, timeout=3) as r:
            got = json.load(r)
    except (OSError, ValueError):
        return []
    got = got.get("voices", []) if isinstance(got, dict) else got
    return [v if isinstance(v, str) else v.get("name") or v.get("id") for v in got]


def speech_server(url, rate, body, headers, voices, warm="Hello, how are you?"):
    """An engine that is a server elsewhere. voices() lists what it can speak with; the first is the default."""
    @native(rate, warm)
    def gen(text, voice):
        ask = {**body, "input": text, "voice": voice or voices()[0], "response_format": "pcm", "stream_format": "audio"}
        yield from guarded(urllib.request.urlopen(urllib.request.Request(speech_url(url), json.dumps(ask).encode(),
                                                                         {"content-type": "application/json", **headers}), timeout=60), rate, text)
    gen.voices, gen.remote = voices, True
    return gen


def guarded(r, rate, text):
    """A server's s16le stream as float chunks, cut after 1.5 s of near-silence or at 0.2 s per character plus 2 s."""
    odd, left = b"", int((2 + 0.2 * len(text)) * rate * 2)
    quiet = []
    try:
        while left > 0 and (chunk := r.read1(1 << 14)):
            left -= len(chunk)
            chunk, odd = odd + chunk, b""
            if len(chunk) % 2:
                chunk, odd = chunk[:-1], chunk[-1:]
            out = np.frombuffer(chunk, "<i2").astype(np.float32) / 32768
            if len(out) and np.sqrt(np.mean(out ** 2)) < 0.01:
                quiet.append(out)
                if sum(map(len, quiet)) > 1.5 * rate:
                    break
                continue
            yield np.concatenate(quiet + [out])
            quiet = []
    finally:
        r.close()


def elevenlabs():
    """ElevenLabs' streaming endpoint. TTS_ELEVEN_VOICES names its voices ("podcast_m=<voice id> en_x=<id>"), so a voice
    keeps its name across engines; the first is the default. A voice id speaks as itself. A first byte later than
    TTS_ELEVEN_WAIT seconds is an error, for speak() to fall back on."""
    key = os.environ.get("TTS_ELEVEN_KEY") or next((line.split("=", 1)[1].strip() for line in open(os.path.expanduser(os.environ["TTS_ELEVEN_KEY_FILE"]))
                                                    if line.startswith("ELEVENLABS_API_KEY=")), None)
    model = os.environ.get("TTS_ELEVEN_MODEL") or "eleven_flash_v2_5"
    named = dict(v.split("=", 1) for v in (os.environ.get("TTS_ELEVEN_VOICES") or "").split())
    base = os.environ.get("TTS_ELEVEN_URL") or "https://api.elevenlabs.io"

    @native(SAMPLE_RATE, "Merhaba, nasılsın?")
    def gen(text, voice, lang=None):
        voice = voice if voice in named or eleven.is_id(voice) else next(iter(named))
        yield from guarded(request(text, voice, lang, eleven.fields(voice), float(os.environ.get("TTS_ELEVEN_WAIT") or 1.5)), SAMPLE_RATE, text)

    def request(text, voice, lang, fields, wait):
        ask = {"text": text, "model_id": model, **fields}
        if ask["model_id"].startswith("eleven_flash"):
            ask.setdefault("language_code", lang or ("en" if voice.startswith("en_") else LANGS[0]))
        return urllib.request.urlopen(urllib.request.Request(
            f"{base}/v1/text-to-speech/{named.get(voice, voice)}/stream?output_format=pcm_{SAMPLE_RATE}", json.dumps(ask).encode(),
            {"content-type": "application/json", "xi-api-key": key}), timeout=wait)

    def get(path, **query):
        query = urllib.parse.urlencode({k: v for k, v in query.items() if v})
        with urllib.request.urlopen(urllib.request.Request(f"{base}/{path}?{query}", headers={"xi-api-key": key}), timeout=10) as r:
            return json.load(r)["voices"]

    def find(lang, words, **filters):
        """The account's own voices first, then the library's: name, labels, description and how much each is used."""
        order = filters.pop("sort", "")
        label = "gender", "age", "accent", "descriptive", "use_case"
        style = filters.pop("style", "")
        own = [] if style else get("v2/voices", search=words, voice_type="personal", page_size=20, **filters)
        library = get("v1/shared-voices", search=words, language=lang, descriptives=style, sort=order or "trending", page_size=30, **filters)
        return [{"id": v["voice_id"], "name": v["name"], "own": True, "about": v.get("description") or "", "preview": v.get("preview_url"),
                 **{k: (v.get("labels") or {}).get(k) for k in label}} for v in own] + \
               [{"id": v["voice_id"], "name": v["name"], "own": False, "about": v.get("description") or "", "preview": v.get("preview_url"),
                 "people": v.get("cloned_by_count"), "year": v.get("usage_character_count_1y"), "week": v.get("usage_character_count_7d"),
                 "rate": v.get("rate"), **{k: v.get(k) for k in label}} for v in library]

    def name_of(voice):
        return next((v["name"] for v in get("v2/voices", voice_ids=voice)), "")

    def check(voice, lang, fields):
        with request("Tamam." if lang == "tr" else "Okay.", voice, lang, fields, 20) as r:  # a library voice took 7 to 8 s the first time ever, 0.3 s after
            if not r.read():
                raise OSError("it gave no audio")
    gen.voices, gen.remote, gen.takes_lang = lambda: list(named), True, True
    gen.find, gen.check, gen.name_of = find, check, name_of
    return gen


def kokoro_stream(tts, text, voice):
    import asyncio
    stream = tts.create_stream(text, voice=voice, lang="en-us")
    loop = asyncio.new_event_loop()
    try:
        while True:
            yield loop.run_until_complete(anext(stream))[0]
    except StopAsyncIteration:
        pass
    finally:
        loop.close()


def pcm(synth, text, voice, rate, lang=None):
    """The engine's chunks as s16le at rate."""
    rs = None if synth.rate == rate else soxr.ResampleStream(synth.rate, rate, 1, dtype="float32")
    for c in synth(text, voice, lang) if hasattr(synth, "takes_lang") else synth(text, voice):
        c = np.asarray(c, np.float32)
        yield s16(rs.resample_chunk(c) if rs else c)
    if rs:
        yield s16(rs.resample_chunk(np.zeros(0, np.float32), last=True))


async def voices(request):
    listed = {n: asyncio.to_thread(synth.voices) for n, synth in ENGINES.items() if hasattr(synth, "voices")}
    return web.json_response({n: await got for n, got in listed.items()})


def as_engine(voice, name):
    """The engine and the voice on it to speak with, for a request of this voice on engine name (persons.json's table)."""
    if eleven.is_id(voice) and "elevenlabs" in ENGINES:
        return "elevenlabs", voice
    if voice not in SHIPPED:
        return name, voice
    table = SHIPPED[voice]
    if name not in table and name in SPEAKS:
        name = next((e for e in table if e in ENGINES and SPEAKS.get(e) == SPEAKS[name]), name)
    got = table.get(name)
    path = f"{HERE}/voices/{got}"
    return name, path if got and os.path.isfile(path) else got


def lang_engine(lang):
    """The engine this language speaks with, as the talker chooses it."""
    name = os.environ.get(f"TALK_TTS_ENGINE_{lang.upper()}") or (os.environ.get("TALK_TTS_ENGINE") if lang == LANGS[0] else None)
    return name if name in ENGINES else NAMES[0]


def lang_voices(lang):
    name = lang_engine(lang)
    own = ENGINES[name].voices() if hasattr(ENGINES[name], "voices") else []
    if name in ("higgs", "elevenlabs"):
        own = [v for v in own if v.startswith("en_") == (lang == "en")]
    return list(dict.fromkeys([*SHIPPED, *own]))


def picks():
    try:
        with open(f"{STATE}/voice.json", encoding="utf-8") as f:
            return json.load(f)
    except (OSError, ValueError):
        return {}


def voice_list():
    chosen, out = picks(), {}
    for lang in LANGS:
        with open(f"{HERE}/lang/{lang}.json", encoding="utf-8") as f:
            line = json.load(f)["VOICE_SAMPLE"]
        env = os.environ.get(f"TALK_TTS_VOICE_{lang.upper()}") or (os.environ.get("TALK_TTS_VOICE") if lang == LANGS[0] else None)
        current, names = chosen.get(lang) or env, lang_voices(lang)
        out[lang] = {"voices": [*names, *([current] if eleven.is_id(current) else [])], "current": current, "sample": line}
        if current and (about := eleven.remembered().get(current)):
            out[lang]["picked"] = about
    return out


async def voice_get(request):
    return web.json_response(await asyncio.to_thread(voice_list))


async def voice_pick(request):
    body = await request.json()
    lang, voice, given = body.get("lang") or LANGS[0], body.get("voice"), body.get("with")
    by_id = eleven.is_id(voice) and "elevenlabs" in ENGINES
    if lang not in LANGS or not by_id and voice not in await asyncio.to_thread(lang_voices, lang):
        return web.Response(status=400, text=f"no voice {voice} in {lang}")
    if by_id or given is not None:
        name = as_engine(voice, lang_engine(lang))[0]
        if name != "elevenlabs" or not isinstance(given or {}, dict):
            return web.Response(status=400, text=f"\"with\" is a JSON object of ElevenLabs request fields, and {voice} speaks on {name}")
        try:
            await asyncio.to_thread(ENGINES[name].check, voice, lang, eleven.fields(voice) if given is None else given)
        except OSError as e:
            return web.Response(status=502, text=f"ElevenLabs can't speak with {voice}, so the voice stays as it was: {refusal(e)}")
        DOWN.pop(name, None)
        try:
            name = await asyncio.to_thread(ENGINES[name].name_of, voice) if by_id else voice
        except OSError:  # a key that may speak but not look voices up
            name = ""
        eleven.remember(voice, name=name, **({} if given is None else {"with": given}))
    eleven.write(f"{STATE}/voice.json", {**picks(), lang: voice})
    return web.json_response(await asyncio.to_thread(voice_list))


def refusal(e):
    """What ElevenLabs answered with an error, in its own words."""
    if not isinstance(e, urllib.error.HTTPError):
        return str(e)
    said = e.read().decode(errors="replace")
    try:
        said = json.loads(said)["detail"]
        said = said["message"] if isinstance(said, dict) else str(said)
    except (ValueError, KeyError, TypeError):
        pass
    return f"{said[:300]} ({e.code})"


async def voice_find(request):
    lang = request.query.get("lang") or LANGS[0]
    if "elevenlabs" not in ENGINES:
        return web.Response(status=400, text="finding voices needs the elevenlabs engine (TTS_ENGINES in voice.env)")
    try:
        rows = await asyncio.to_thread(ENGINES["elevenlabs"].find, lang, request.query.get("q", ""),
                                       **{k: request.query.get(k, "") for k in ("gender", "age", "accent", "style", "use_cases", "sort")})
    except OSError as e:
        return web.Response(status=502, text=f"ElevenLabs didn't search: {refusal(e)}")
    return web.json_response(rows)


def on_call():
    try:
        with urllib.request.urlopen(f"http://127.0.0.1:{os.environ.get('DELTA_CALL_PORT') or 8807}/status", timeout=2) as r:
            st = json.load(r)
    except (OSError, ValueError, http.client.HTTPException):
        return False
    return st.get("call") != "idle" or st.get("app") not in (None, "connected")


def render_sample(path, name, voice, text, lang):
    with LOCK:
        audio = b"".join(pcm(ENGINES[name], text, voice, SAMPLE_RATE, lang))
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with wave.open(path + ".tmp", "wb") as w:
        w.setnchannels(1)
        w.setsampwidth(2)
        w.setframerate(SAMPLE_RATE)
        w.writeframes(audio)
    os.replace(path + ".tmp", path)


async def voice_sample(request):
    lang, voice, text = (request.query.get(k, "") for k in ("lang", "voice", "text"))
    if lang not in LANGS or not text or voice not in (await asyncio.to_thread(voice_list))[lang]["voices"]:
        return web.Response(status=400, text="want a language this line speaks, one of its voices and a text")
    name, made = as_engine(voice, lang_engine(lang))
    path = f"{MODELS}/samples/" + hashlib.sha1(f"{name}|{made}|{eleven.fields(voice) or ''}|{text[:1000]}".encode()).hexdigest() + ".wav"
    if not os.path.exists(path):
        if await asyncio.to_thread(on_call):
            return web.Response(status=409, text="a call is on")
        await asyncio.to_thread(render_sample, path, name, made, text[:1000], lang)
    return web.FileResponse(path, headers={"content-type": "audio/wav"})


def stand_in(voice, backup, lang):
    """Who speaks on the fallback engine: this voice where that engine has it, else the voice the language is set up with."""
    has = getattr(ENGINES[backup], "voices", list)()
    usual = os.environ.get(f"TALK_TTS_VOICE_{(lang or LANGS[0]).upper()}") or os.environ.get("TALK_TTS_VOICE")
    return usual if voice not in has and usual in has else None if eleven.is_id(voice) else voice


def speak(name, voice, text, rate, lang=None):
    """(engine, chunk) pairs. An engine that fails or stays silent before its first audio hands the text to TTS_FALLBACK
    (as stand_in()), and is skipped for a while after: 15 min when it refused (out of credits, a bad key), 2 min else."""
    backup = os.environ.get("TTS_FALLBACK")
    backup = backup if backup in ENGINES and backup != name else None
    if backup and time.monotonic() < DOWN.get(name, 0):
        name, voice = backup, stand_in(voice, backup, lang)
    got, why, refused = False, "no audio", False
    try:
        for b in pcm(ENGINES[name], text, voice, rate, lang):
            got = True
            yield name, b
        if got or not backup or name == backup:
            return
    except Exception as e:
        if got or not backup or name == backup:
            raise
        why, refused = repr(e), getattr(e, "code", 0) in (401, 402, 403, 429)
    DOWN[name] = time.monotonic() + (900 if refused else 120)
    print(f"{name} failed before any audio ({why}), so {backup} speaks for {'15' if refused else '2'} min", flush=True)
    for b in pcm(ENGINES[backup], text, stand_in(voice, backup, lang), rate, lang):
        yield backup, b


async def speech(request):
    body = await request.json()
    loop, q, gone = asyncio.get_running_loop(), asyncio.Queue(), threading.Event()

    def run():
        try:
            with LOCK:
                name = body.get("engine") if body.get("engine") in ENGINES else NAMES[0]
                name, voice = as_engine(body.get("voice"), name)
                for got in speak(name, voice, body["input"], int(body.get("sample_rate") or 16000), body.get("lang")):
                    if gone.is_set():
                        break
                    loop.call_soon_threadsafe(q.put_nowait, got)
        finally:
            loop.call_soon_threadsafe(q.put_nowait, None)

    threading.Thread(target=run, daemon=True).start()
    got = await q.get()
    resp = web.StreamResponse(headers={"content-type": "audio/pcm", **({"x-engine": got[0]} if got else {})})
    try:
        await resp.prepare(request)
        while got is not None:
            await resp.write(got[1])
            got = await q.get()
        await resp.write_eof()
    finally:
        gone.set()
    return resp


if __name__ == "__main__":
    p = argparse.ArgumentParser()
    p.add_argument("--engine", required=True)
    p.add_argument("--port", type=int, default=8811)
    p.add_argument("--threads", type=int, default=4)
    p.add_argument("--warm-only", action="store_true", help="fetch and load the engines, then exit")
    a = p.parse_args()
    NAMES = a.engine.split(",")
    LOCK, ENGINES = threading.Lock(), {n: engine(n, a.threads) for n in NAMES}
    for n, synth in ENGINES.items():
        try:
            for _ in synth(synth.warm, None):
                pass
        except (OSError, IndexError) as e:
            if not hasattr(synth, "remote"):
                raise
            print(f"{n}: its server gave no audio ({e}), so calls stay silent until it does", flush=True)
    if a.warm_only:
        raise SystemExit
    app = web.Application()
    app.router.add_post("/v1/audio/speech", speech)
    app.router.add_get("/v1/voices", voices)
    app.router.add_get("/api/voices", voice_get)
    app.router.add_post("/api/voices", voice_pick)
    app.router.add_get("/api/voices/sample", voice_sample)
    app.router.add_get("/api/voices/find", voice_find)
    web.run_app(app, host="127.0.0.1", port=a.port, print=lambda *_: print(f"ttsd {a.engine} on :{a.port}", flush=True))
