"""ElevenLabs voices by their id: any of theirs can speak, so there is no list of them here. What a voice was picked with
(`atc voice use ID --with JSON`, fields for its requests) is remembered in the state folder's eleven.json, by id or name."""
import json, os, re

STATE = os.path.expanduser(os.environ.get("TALK_STATE") or "~/.local/state/atc/voice")
FILE = f"{STATE}/eleven.json"
ID = re.compile(r"[A-Za-z0-9]{20}")


def is_id(voice):
    return bool(voice and ID.fullmatch(voice))


def remembered():
    try:
        with open(FILE, encoding="utf-8") as f:
            return json.load(f)
    except (OSError, ValueError):
        return {}


def fields(voice):
    return remembered().get(voice, {}).get("with", {})


def remember(voice, **what):
    write(FILE, {**(had := remembered()), voice: {**had.get(voice, {}), **what}})


def write(path, doc):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path + ".tmp", "w", encoding="utf-8") as f:
        json.dump(doc, f, ensure_ascii=False)
    os.replace(path + ".tmp", path)
