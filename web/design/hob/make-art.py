"""Rebuild the review-only artwork: python3 make-art.py /path/to/uploads (Pillow).

Polygons are rough garment masks traced on a 500px square reference. Limiting
the tint to the yellow-green pigment keeps the paper, ink and skin intact.
These are art-direction proofs, not production character masters.
"""
from pathlib import Path
import sys
from PIL import Image, ImageDraw, ImageFilter, ImageFont

source = Path(sys.argv[1])
output = Path(__file__).with_name('art')
output.mkdir(exist_ok=True)
names = ['rest', 'pixel', 'ask', 'face', 'work', 'welcome', 'key', 'wordmark', 'cottage']
widths = [340, 64, 270, 128, 480, 430, 255, 220, 90]
shirts = {
    'ask': [(112,240),(130,223),(122,250),(145,250),(161,227),(175,202),(190,193),(198,185),(205,207),(250,235),(277,237),(303,213),(318,171),(345,191),(365,217),(386,239),(410,304),(393,341),(359,329),(360,297),(335,308),(315,349),(231,345),(252,290),(215,255),(176,293),(129,305)],
    'rest': [(199,305),(218,285),(258,297),(285,289),(304,269),(309,241),(322,218),(349,230),(369,265),(391,292),(391,316),(403,350),(348,367),(306,353),(302,333),(250,323),(239,343),(211,335)],
    'work': [(286,291),(302,257),(319,239),(346,250),(358,264),(381,278),(388,277),(396,294),(376,307),(360,305),(362,325),(375,343),(307,338),(270,325)],
    'key': [(152,256),(175,249),(192,265),(215,278),(249,291),(275,277),(303,253),(321,251),(343,264),(356,294),(376,321),(392,355),(394,386),(375,396),(350,388),(351,452),(324,470),(147,470),(126,439),(140,393),(99,395),(86,376),(91,344),(113,303),(133,274)],
}

def tinted(im, name, hue):
    mask = Image.new('L', im.size)
    ImageDraw.Draw(mask).polygon([(round(x*im.width/500), round(y*im.height/500)) for x,y in shirts[name]], fill=255)
    mask = mask.filter(ImageFilter.GaussianBlur(1.2))
    h,s,v = im.convert('RGB').convert('HSV').split()
    pigment = h.point(lambda n: max(0, min(1,(n-18)/9,(74-n)/12))*255)
    # Composite only where both the garment and its pigment are present.
    blend = Image.composite(pigment, Image.new('L', im.size), mask)
    cloth = Image.merge('HSV',(h.point(lambda n:(hue+int((n-42)*.32))%256),s.point(lambda n:min(185, n*1.25+14)),v)).convert('RGB')
    result = Image.composite(cloth, im.convert('RGB'), blend).convert('RGBA')
    result.putalpha(im.getchannel('A'))
    return result

for number, (name, width) in enumerate(zip(names, widths), start=1):
    im = Image.open(next(source.glob(f'*-{number}.png'))).convert('RGBA')
    bounds = im.getchannel('A').point(lambda a:255 if a>10 else 0).getbbox()
    for dye in (['moss','clay','indigo'] if name in shirts else ['moss']):
        art = im if dye=='moss' else tinted(im, name, 12 if dye=='clay' else 150)
        art = art.crop(bounds)
        art.thumbnail((width, 500), Image.Resampling.LANCZOS)
        suffix = '' if dye=='moss' else '-'+dye
        art.save(output / (name + suffix + '.webp'), quality=86, method=6)

# One piece of fixed display lettering is enough for the study. Keep an
# accessible text equivalent in HTML; no large colour TTF is needed at runtime.
im = Image.new('RGBA', (1200,350))
f = ImageFont.truetype(str(source / 'MossAndEmber-Regular.ttf'), 160)
ImageDraw.Draw(im).text((0,0), 'The Hearth', font=f, embedded_color=True, fill='#332d23')
im.crop(im.getbbox()).save(output/'hearth-lettering.webp', quality=94, method=6)
