"""Every time in the film, in seconds. Picture, sound and voice all read this file."""
FPS = 60
FPS3D = 60
BEAT = .5
MOON = dict(low=0, boots=3.35, side=4.52, touch=5.0, face=6.1, hop_shot=9.35, hop=9.95, title=10.4, laptop=11.9, desktop=15.3, four=(16.02, 16.36),
            server=17.0, eight=[17.35+.16*i for i in range(6)], wake=18.80, dive=19.85, cut=20.5,
            end=81.5, radio=81.6, tabwide=85.4, tab=87.0)
T = dict(cut=20.5, all=20.55, wall=21.8, fall=24.1, mark=25.0, word=26.0,
         rigts=27.5, code=28.4, two_open=29.45, two_close=31.05, repo=32.5, apply=34.5, enter=36.9, snap=38.0, flood=40.4, two=40.7, dot=42.9,
         tools=44.6, agents=46.3, secrets=49.4, sync=52.0, edit=52.9, turn=53.6, up=54.9, down=55.5, file=57.2, push=57.9, ask=59.0, yes=60.6,
         undo=63.0, restore=64.7, why=66.5, me=70.0, stack=72.0, win=75.55, mac=76.05, linux=76.62, cat=77.35, brand=77.6, url=78.0)
END = 90.6
VOICE = dict(moon=.9, today=6.25, two=10.45, laptop=12.0, desktop=15.4, server=17.1, tired=18.95, wall=20.95, made=25.05, write=27.65, repo=32.25,
             apply=34.55, everywhere=40.65, dotfiles=43.05, tools=44.75, agents=46.4, secrets=49.55, sync=52.1, ask=57.4, aside=60.75,
             back=63.1, why=66.6, me=70.15, rust=72.2, open=73.45, runs=74.8, houston=81.75)
