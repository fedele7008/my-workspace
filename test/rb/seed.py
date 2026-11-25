# Seeds users, a group and the two repositories into Review Board. Run through
# `rb-site manage /site shell -- -c "exec(open('/mw-seed/seed.py').read())"` as user
# reviewboard (see test/rb/stack.sh). Idempotent (get_or_create, set_password).
# It runs inside the Review Board image, with that image's own Django and Python.
from django.contrib.auth.models import User
from reviewboard.reviews.models import Group
from reviewboard.scmtools.models import Repository, Tool


def user(name, pw, email, staff=False):
    u, _ = User.objects.get_or_create(username=name, defaults={'email': email})
    u.email = email
    u.set_password(pw)
    u.is_staff = staff
    u.is_superuser = staff
    u.save()
    return u


admin = user('admin', 'admin', 'admin@example.com', True)
dev = user('dev', 'dev', 'dev@example.invalid')
alice = user('alice', 'alice', 'alice@example.invalid')

g, _ = Group.objects.get_or_create(
    name='core', defaults={'display_name': 'Core team', 'mailing_list': ''})
g.users.add(dev, alice)

tool = Tool.objects.get(name='Git')
for r in ('demo-core', 'demo-tools'):
    repo, _ = Repository.objects.get_or_create(
        name=r, defaults={'path': '/repos/%s.git' % r, 'tool': tool})
    # RBTools sends the clone's origin URL; Review Board matches it against path or mirror_path.
    repo.mirror_path = 'git://git.test/%s.git' % r
    repo.save()
