#!/usr/bin/env python
# -*- coding: utf-8 -*-
# Introspects the REAL RBTools 0.6.x argparse parsers (Python 2.7) and prints one
# JSON document on stdout. It is run by `make gen-rbt-oracle` inside the
# python:2.7-slim container (no network, no host mount); tools/rbt-oracle (Go)
# validates the document and writes the committed oracle files.
#
# Layout of the container's stdin tar, extracted to /w/in:
#   introspect.py
#   RBTools-0.6.tar.gz RBTools-0.6.1.tar.gz RBTools-0.6.2.tar.gz RBTools-0.6.3.tar.gz
#
# Driver mode (no arguments): for each release, pip-install it offline into
# /w/<release>, then run this file again with `--child <release>` so every release
# gets a fresh interpreter (PYTHONPATH=/w/<release>), and merge the answers.
#
# Child mode: build each verb's parser exactly as rbtools.commands.Command does
# (create_parser with an empty config, then the REMAINDER `args` positional that
# run_from_argv adds) and dump its actions. For 0.6.3 the child also captures
# `rbt help` (stdout), `rbt --version` (stderr) and replays a generated list of
# argv lists through the real parse_args to build the corpus.
import argparse
import json
import os
import random
import StringIO
import subprocess
import sys

RELEASES = ['0.6', '0.6.1', '0.6.2', '0.6.3']
WORK = '/w'
IN_DIR = '/w/in'

# Every dest starts as this exact list object; a dest that still holds it after a
# parse was never assigned by argparse (even when the value given equals the real
# default). `append` copies a list default, so -I ends up with a different object.
SENTINEL = []


class ParseFail(Exception):
    pass


_REAL_ERROR = argparse.ArgumentParser.error


def _raise_error(self, message):
    raise ParseFail(message)


def verbs_of(pkg_resources):
    names = set()
    for ep in pkg_resources.iter_entry_points('rbtools_commands'):
        names.add(ep.name)
    return sorted(names)


def load_command(pkg_resources, verb):
    ep = pkg_resources.get_entry_info('rbtools', 'rbtools_commands', verb)
    # resolve() imports the class without dependency resolution (RBTools 0.6 has
    # no install_requires on 2.7); older setuptools only have load(False).
    cls = ep.resolve() if hasattr(ep, 'resolve') else ep.load(False)
    return cls()


def build_parser(command):
    parser = command.create_parser({})
    parser.add_argument('args', nargs=argparse.REMAINDER)
    return parser


def takes_of(action):
    if action.nargs == 0:
        return 'none'
    if action.nargs is None:
        return 'value'
    if action.nargs == '?':
        return 'optional'
    raise ValueError('unsupported nargs %r for %r' % (action.nargs, action.option_strings))


def dump_options(parser):
    out = []
    for a in parser._actions:
        if not a.option_strings:
            continue
        out.append({
            'strings': list(a.option_strings),
            'dest': a.dest,
            'takes': takes_of(a),
            'choices': list(a.choices) if a.choices is not None else None,
            'const': a.const if isinstance(a.const, (basestring, type(None))) else repr(a.const),
        })
    return out


def classify_error(message):
    if 'ambiguous option' in message:
        return 'ambiguous'
    if 'unrecognized arguments' in message:
        return 'unrecognized'
    if 'expected' in message and 'argument' in message:
        return 'expected-argument'
    if 'invalid choice' in message:
        return 'invalid-choice'
    if 'ignored explicit argument' in message:
        return 'ignored-explicit'
    raise ValueError('unclassified argparse error: %r' % message)


def error_index(kind, message, args):
    # Only the two classes whose message names the offending token; -1 otherwise.
    if kind == 'ambiguous':
        # "ambiguous option: --target could match --target-groups, --target-people"
        tok = message.split('ambiguous option: ', 1)[1].split(' could match ', 1)[0]
        return args.index(tok)
    if kind == 'unrecognized':
        first = message.split('unrecognized arguments: ', 1)[1].split(' ')[0]
        return args.index(first)
    return -1


def run_case(command, verb, args):
    parser = build_parser(command)
    for a in parser._actions:
        if a.option_strings:
            a.default = SENTINEL
    case = {'verb': verb, 'args': args}
    try:
        ns = parser.parse_args(args)
    except ParseFail as e:
        message = str(e)
        kind = classify_error(message)
        case.update({'dests': [], 'rest': [], 'error': kind,
                     'error_index': error_index(kind, message, args)})
        return case
    dests = []
    values = {}
    for a in parser._actions:
        if a.option_strings and getattr(ns, a.dest) is not SENTINEL:
            dests.append(a.dest)
            got = getattr(ns, a.dest)
            # the string argparse kept (the last one when an option repeats)
            if isinstance(got, basestring):
                values[a.dest] = got
    case.update({'dests': sorted(set(dests)), 'rest': list(ns.args), 'error': '',
                 'error_index': -1, 'values': values})
    return case


def value_for(spec):
    if spec['choices']:
        return spec['choices'][0]
    return 'val'


def unique_prefix_len(name, all_longs):
    # Smallest k whose prefix `--name[:k]` selects exactly one long option string.
    for k in range(1, len(name) + 1):
        pre = '--' + name[:k]
        if len([s for s in all_longs if s.startswith(pre)]) == 1:
            return k
    return len(name)


def gen_args(verb, opts, rng):
    """argv lists (after the verb) exercising the corners the detector must match."""
    cases = []
    add = cases.append
    longs = []
    shorts = []
    for o in opts:
        for s in o['strings']:
            (longs if s.startswith('--') else shorts).append(s)
    by_string = {}
    for o in opts:
        for s in o['strings']:
            by_string[s] = o

    def with_value(s):
        o = by_string[s]
        if o['takes'] == 'value':
            return [s, 'val']
        return [s]

    for o in opts:
        for s in o['strings']:
            takes = o['takes']
            add(with_value(s))
            if takes == 'optional':
                add([s, value_for(o)])
                add([s, 'HEAD'])
                add([s, '--'])
                add([s, '-5'])
            if takes == 'value':
                add([s, '--', 'val'])
                add([s, '-5'])
                add([s])
                add([s, '--publish'])
                add([s, '-d'])
                add([s, 'a b'])
                add([s, ''])
            if s.startswith('--'):
                add([s + '=val'])
                add([s + '=a b'])
                add([s + '='])
                name = s[2:]
                ku = unique_prefix_len(name, longs)
                for k in sorted(set([1, ku - 1, ku, len(name) - 1])):
                    if k < 1 or k >= len(name):
                        continue
                    pre = '--' + name[:k]
                    if takes == 'value':
                        add([pre, 'val'])
                        add([pre + '=val'])
                    else:
                        add([pre])
                        add([pre + '=val'])
            else:
                if takes == 'value':
                    add([s + 'VAL'])
                    add([s + '=VAL'])
                    add([s + ' VAL'])
                elif takes == 'optional':
                    add([s + 'yes'])
                    add([s + 'HEAD'])
                else:
                    add([s + 'Z'])
                    add([s + '=x'])
    # bundles of two short flags, the second possibly taking a value
    for a in shorts:
        for b in shorts:
            ob = by_string[b]
            cluster = a + b[1:]
            if ob['takes'] == 'value':
                add([cluster, 'val'])
                add([cluster + 'VAL'])
            elif ob['takes'] == 'optional':
                add([cluster])
                add([cluster, 'yes'])
                add([cluster + 'yes'])
            else:
                add([cluster])
    # positionals, terminators, spaces, negative numbers, unknown options
    pool_flags = [s for s in longs + shorts if by_string[s]['takes'] == 'none']
    pool_vals = [s for s in longs + shorts if by_string[s]['takes'] == 'value']
    add([])
    add(['HEAD'])
    add(['HEAD', 'HEAD2'])
    add([''])
    add(['-'])
    add(['--'])
    add(['--', '--'])
    add(['-5'])
    add(['-1.5'])
    add(['-5\n'])
    add(['-.5'])
    add(['-5.'])
    add(['a b'])
    add(['-x y'])
    add(['--bogus'])
    add(['--bogus', 'val'])
    add(['-Z'])
    add(['--bogus=1'])
    add(['HEAD', '--bogus'])
    add(['--bogus', 'HEAD', '--bogus'])
    add(['--', '--bogus'])
    for s in pool_flags[:6]:
        add(['HEAD', s])
        add([s, 'HEAD'])
        add(['--', s])
        add([s, '--', s])
    for s in pool_vals[:6]:
        add(['HEAD', s, 'val'])
        add([s, 'val', 'HEAD', s, 'val'])
        add(['--', s, 'val'])
        add([s, 'val', '--', s, 'val'])
        add(['HEAD', s + '=val'])
        add([s + '=a b', 'HEAD'])
    # prefixes after the first positional and after a bare --: the classification
    # pass sees them before argparse stops parsing options
    for s in longs[:8]:
        add(['HEAD', s[:3]])
        add(['--', s[:3]])
    # fixed-seed random compositions of valid-looking tokens
    tokens = []
    for s in longs + shorts:
        tokens.append(with_value(s))
        if s.startswith('--'):
            tokens.append([s + '=val'])
            if len(s) > 4:
                tokens.append([s[:len(s) - 1] + ('=val' if by_string[s]['takes'] == 'value' else '')])
    tokens.append(['HEAD'])
    tokens.append(['--'])
    tokens.append(['a b'])
    tokens.append(['-5'])
    tokens.append(['--bogus'])
    for _ in range(150 if verb == 'post' else 30):
        n = rng.randint(1, 4)
        argv = []
        for _ in range(n):
            argv.extend(rng.choice(tokens))
        add(argv)
    if verb == 'post':
        # the bug spellings and last-wins, named explicitly so the real parser pins
        # --bug itself (it is no generated prefix case) and the value argparse kept
        add(['--bug', 'val'])
        add(['--bug=val'])
        add(['--bugs', 'val'])
        add(['--bugs-closed', 'a', '--bugs-closed', 'b'])
        add(['--bugs-closed=a,b'])
        add(['--bug', 'a', '--bugs-closed', 'b'])
    seen = set()
    out = []
    for c in cases:
        key = tuple(c)
        if key not in seen:
            seen.add(key)
            out.append(c)
    return out


def capture_main(argv):
    """Run rbtools.commands.main.main with sys.argv set; return (stdout, stderr)."""
    from rbtools.commands import main as rbt_main
    out, err = StringIO.StringIO(), StringIO.StringIO()
    old = sys.argv, sys.stdout, sys.stderr
    sys.argv, sys.stdout, sys.stderr = argv, out, err
    try:
        try:
            rbt_main.main()
        except SystemExit:
            pass
    finally:
        sys.argv, sys.stdout, sys.stderr = old
    return out.getvalue(), err.getvalue()


def child(release):
    import pkg_resources
    os.environ.pop('COLUMNS', None)
    argparse.ArgumentParser.error = _raise_error
    verbs = verbs_of(pkg_resources)
    options = {}
    commands = {}
    for verb in verbs:
        commands[verb] = load_command(pkg_resources, verb)
        options[verb] = dump_options(build_parser(commands[verb]))
    doc = {'release': release, 'verbs': verbs, 'options': options}
    if release == RELEASES[-1]:
        # capture_main needs the real error() for argparse's own exits
        argparse.ArgumentParser.error = _REAL_ERROR
        helptxt, _ = capture_main(['rbt', 'help'])
        _, version_err = capture_main(['rbt', '--version'])
        argparse.ArgumentParser.error = _raise_error
        corpus = []
        rng = random.Random(20261124)
        for verb in verbs:
            for args in gen_args(verb, options[verb], rng):
                corpus.append(run_case(commands[verb], verb, args))
        doc.update({'help': helptxt, 'version': version_err, 'corpus': corpus})
    json.dump(doc, sys.stdout, sort_keys=True)


def driver():
    if not os.path.isdir(WORK):
        raise SystemExit('introspect: %s is missing' % WORK)
    env_base = dict(os.environ)
    env_base.pop('PYTHONIOENCODING', None)
    env_base.pop('PYTHONPATH', None)
    result = {'releases': RELEASES, 'by_release': {}}
    for rel in RELEASES:
        target = os.path.join(WORK, rel)
        tarball = os.path.join(IN_DIR, 'RBTools-%s.tar.gz' % rel)
        rc = subprocess.call([
            sys.executable, '-m', 'pip', 'install', '--quiet', '--no-deps', '--no-index',
            '--no-cache-dir', '--disable-pip-version-check', '--target', target, tarball],
            stdout=sys.stderr)
        if rc != 0:
            raise SystemExit('introspect: pip install of %s failed (%d)' % (rel, rc))
        env = dict(env_base)
        env['PYTHONPATH'] = target
        env['HOME'] = os.path.join(WORK, 'home-' + rel)
        os.makedirs(env['HOME'])
        p = subprocess.Popen([sys.executable, os.path.abspath(__file__), '--child', rel],
                             env=env, stdout=subprocess.PIPE)
        out, _ = p.communicate()
        if p.returncode != 0:
            raise SystemExit('introspect: child for %s failed (%d)' % (rel, p.returncode))
        result['by_release'][rel] = json.loads(out)
    json.dump(result, sys.stdout, sort_keys=True)


if __name__ == '__main__':
    if len(sys.argv) == 3 and sys.argv[1] == '--child':
        child(sys.argv[2])
    elif len(sys.argv) == 1:
        driver()
    else:
        raise SystemExit('usage: introspect.py [--child RELEASE]')
