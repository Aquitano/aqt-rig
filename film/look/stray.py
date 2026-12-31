"""Finds single frames that don't belong: python look/stray.py film.mp4"""
import cv2, sys, numpy as np
c = cv2.VideoCapture(sys.argv[1]); f = []
while True:
    o, x = c.read()
    if not o: break
    f.append(cv2.resize(x, (160, 90)).astype(np.float32))
f = np.array(f); a = np.abs(f[1:-1]-f[:-2]).mean((1, 2, 3)); b = np.abs(f[2:]-f[1:-1]).mean((1, 2, 3)); d = np.abs(f[2:]-f[:-2]).mean((1, 2, 3)); m = np.minimum(a, b)
print(len(f), "frames; stray:", [round((i+1)/30, 2) for i in np.where((m > 3) & (d < .5*m))[0]])
