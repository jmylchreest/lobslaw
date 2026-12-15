import { portraitColors } from "./HobPortrait";

// The animated parts share a 340 × 214 stage. Keep the head and hat pivots in sync with terminate.css.
export function TerminationScene({ cast, done }: { cast: number[]; done: boolean }) {
  const [cloth, skin, hair] = portraitColors(cast[0]);
  return <svg className={done ? "hb-farewell done" : "hb-farewell"} viewBox="0 0 340 214" aria-hidden="true" xmlns="http://www.w3.org/2000/svg">
    <defs>
      <linearGradient id="court-brass" x2=".4" y2="1">
        <stop stopColor="#ffe6a0"/>
        <stop offset=".5" stopColor="#d9a449"/>
        <stop offset="1" stopColor="#91521d"/>
      </linearGradient>
      <g id="court-leaves" stroke="#59663c" strokeLinecap="round">
        <path fill="none" d="M0 0Q17 21 48 25M23 18L36 15M30 20L35 28" strokeWidth="1.6"/>
        <path fill="#8a9b56" d="M12 11Q18 -6 34 3Q23 15 12 11M27 19Q38 4 52 13Q44 22 27 19M39 24Q53 18 62 31Q47 35 39 24"/>
        <path fill="#60763c" d="M13 12Q17 25 5 33Q-1 20 13 12M25 18Q32 30 22 40Q13 30 25 18M34 22Q46 27 44 41Q30 35 34 22"/>
        <g fill="#b45533" stroke="#884122"><circle cx="9" cy="12" r="3"/><circle cx="4" cy="9" r="3.4"/><circle cx="3" cy="16" r="3"/>
        </g>
      </g>
      <g id="court-stud" stroke="#81542b" strokeWidth="1.3"><circle r="4.5" fill="url(#court-brass)"/>
        <path d="M-1.6 1.6L1.6 -1.6"/>
      </g>
    </defs>
    <use href="#court-leaves" transform="translate(-3 -4) rotate(-10) scale(1.18)"/>
    <use href="#court-leaves" transform="translate(343 -4) scale(-1.18 1.18) rotate(-10)"/>
    <defs>
      <linearGradient id="court-cloth" x1=".1" y1="0" x2=".85" y2="1">
        <stop stopColor={cloth}/>
        <stop offset=".52" stopColor={cloth}/>
        <stop offset="1" stopColor="#28222b"/>
      </linearGradient>
      <radialGradient id="court-face">
        <stop stopColor={skin}/>
        <stop offset=".78" stopColor={skin}/>
        <stop offset="1" stopColor="#dfa575"/>
      </radialGradient>
      <path id="court-star" d="M0 -8L2 -2L7 0L2 2L0 8L-2 2L-7 0L-2 -2Z" fill="#e7ac45"/>
      <g id="court-witness" stroke="#533f2f" strokeWidth="2" strokeLinejoin="round">
        <path d="M-21 1Q-24 -12 -10 -21Q3 -28 17 -17Q26 -9 21 2" fill="#f3c398"/>
        <path d="M-23 -9Q-19 -34 7 -54Q10 -39 16 -35L15 -32Q23 -25 23 -10Q0 -20 -23 -9Z" fill="currentColor"/>
        <path d="M-23 -15Q-1 -24 22 -15L24 -9Q-1 -15 -24 -7Z" fill="currentColor"/>
        <g fill="#fff8e7" strokeWidth="1.4"><circle cx="-7" cy="-5" r="5.5"/><circle cx="8" cy="-5" r="5.5"/>
        </g>
        <path d="M-5 -5V-4M10 -5V-4" strokeWidth="4" strokeLinecap="round"/>
      </g>
    </defs>
    <g className="scene">
      {cast.length > 1 && <g className="peep">
        <use href="#court-witness" transform="translate(42 103) rotate(-9)" color={portraitColors(cast[1])[0]} />
        {cast.length > 2 && <use href="#court-witness" transform="translate(89 103) scale(.85)" color={portraitColors(cast[2])[0]} />}
        <path d="M10 106Q49 100 118 104" fill="none" stroke="#8b603c" strokeWidth="4" strokeLinecap="round"/>
        <use href="#court-leaves" transform="translate(25 102) scale(.68)"/>
        <use href="#court-leaves" transform="translate(97 102) rotate(19) scale(.48)"/>
      </g>}
      <g className="silence" fill="var(--hb-ink)"><circle cx="210" cy="84" r="2.5"/><circle cx="220" cy="84" r="2.5"/><circle cx="230" cy="84" r="2.5"/>
      </g>
      <g fill="#a58658" fillOpacity=".24">
        <ellipse className="ground" cx="160" cy="190" rx="54" ry="6"/>
        <g className="finalShadow"><ellipse cx="145" cy="191" rx="57" ry="6"/><ellipse cx="265" cy="191" rx="43" ry="5"/>
        </g>
      </g>
      <g strokeLinecap="round" strokeLinejoin="round" stroke="#503629" strokeWidth="2.3">
        <g className="coat">
          <path fill="#81502f" d="M137 156L158 157L156 188Q147 194 125 189Q122 176 137 176ZM163 156L184 156L184 176Q199 176 196 189Q173 193 164 188Z"/>
          <path d="M138 172L155 173M166 173L183 172" fill="none" stroke="#ca995c" strokeWidth="3"/>
          <path fill="url(#court-cloth)" d="M140 122Q125 129 116 151L131 161L132 170Q163 177 190 169L188 160L205 152Q201 130 179 122Z"/>
          <path fill={skin} d="M119 151C102 158 118 174 126 165Q137 165 130 155ZM201 151C219 157 203 175 195 165Q184 165 191 155Z"/>
          <path d="M132 151L130 159Q159 166 190 159L188 151Q161 157 132 151Z" fill="#8a5939"/>
          <rect x="153" y="152" width="15" height="11" rx="2" fill="url(#court-brass)"/>
          <path d="M160 140V149M132 151L134 145M189 152L186 145" fill="none"/>
          <path fill="#bd583d" d="M149 133L144 152L132 149L144 131Z"/>
          <path fill="#c76542" d="M132 124Q160 135 188 124L189 136Q160 147 130 135Z"/>
        </g>
        <g className="hob-head">
          <path fill={hair} d="M122 107Q107 99 117 83Q117 59 148 61Q194 52 203 84Q211 102 199 105Q208 126 185 133C180 148 133 146 127 130Q110 127 122 107Z"/>
          <path fill="url(#court-face)" d="M127 99Q97 84 119 111L128 115Q139 139 160 137Q186 137 193 114Q210 110 211 94Q200 93 193 100L190 77L127 76Z"/>
          <path fill={hair} d="M126 101Q124 90 121 81L127 70L193 67L199 85L190 101L183 82Q178 92 169 91L172 80Q159 93 141 93L148 82Q131 87 126 101Z"/>
          <path d="M140 102Q142 98 147 99M174 99Q179 98 181 101" fill="none" strokeWidth="1.8"/>
          <g fill="#e97964" opacity=".46" stroke="none"><ellipse cx="137" cy="116" rx="8" ry="4"/><ellipse cx="182" cy="116" rx="8" ry="4"/>
          </g>
          <g className="smile">
            <g fill="#36281f" stroke="none"><ellipse cx="143" cy="109" rx="4.3" ry="5.3"/><ellipse cx="177" cy="109" rx="4.3" ry="5.3"/>
            </g>
            <path d="M142 107h.1M176 107h.1" stroke="#fff7d7" strokeWidth="2.5"/>
            <path d="M154 124Q160 131 167 124" fill="none"/>
          </g>
          <g className="horrified" fill="#fff9ed"><circle cx="143" cy="108" r="8"/><circle cx="177" cy="108" r="8"/>
            <path d="M143 104v2M177 104v2" strokeWidth="4"/><ellipse cx="160" cy="126" rx="4" ry="5" fill="#7d4034"/>
          </g>
          <g className="stare">
            <g className="blink">
              <path d="M136 107L150 109Q145 122 136 107M170 109L184 107Q176 122 170 109" fill="#fffaf0" strokeWidth="1.6"/>
              <path d="M143 110v1M177 110v1" strokeWidth="4"/>
            </g>
            <path d="M154 126L166 125" fill="none"/>
          </g>
          <ellipse cx="160" cy="115" rx="8.7" ry="6" fill="#eea278" stroke="#a55f45" strokeWidth="1.3"/>
        </g>
        <g className="hat">
          <path d="M117 82Q112 63 126 52L124 46Q139 36 134 14Q154 13 176 37L188 41L185 45Q204 59 202 80Q164 68 117 82Z" fill="url(#court-cloth)"/>
          <path d="M126 52Q135 48 147 49M185 45L170 44M135 25Q145 30 146 39" fill="none" stroke="#405d6a" strokeWidth="1.7"/>
          <path d="M114 76Q155 62 203 73L206 86Q164 77 112 89Z" fill={cloth}/>
          <path d="M119 82Q163 72 200 79" stroke="#d1ddcf" strokeWidth="1.7" strokeDasharray="3 5" fill="none"/>
          <path d="M192 74Q190 55 203 48Q208 65 192 74Z" fill="#90a257"/>
          <use href="#court-stud" x="192" y="74"/>
        </g>
      </g>
      <g className="burst">
        <path d="M160 82L181 113L232 87L211 125L278 149L207 152L207 192L163 161L134 190L127 154L61 162L112 131L78 98L138 116Z" fill="#edb445"/>
        <path d="M149 115L168 130L204 116L189 138L235 145L172 149L134 165L136 147L95 150L139 135Z" fill="#fff4ce"/>
      </g>
      <path className="slash" d="M28 155L292 113L310 118L67 157Z" fill="#ca5334"/>
      <g className="puff" fill="#dfc8a7"><circle cx="124" cy="172" r="13"/><circle cx="156" cy="160" r="22"/><circle cx="182" cy="172" r="14"/>
      </g>
      <g className="sparks">
        <use href="#court-star"/>
        <use href="#court-star"/>
        <use href="#court-star"/>
        <use href="#court-star"/>
        <use href="#court-star"/>
      </g>
    </g>
  </svg>;
}
