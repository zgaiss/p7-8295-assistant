package com.xiaopeng.clusterassist;

/** Presentation tokens from the XPHelper day/night system. */
final class CarStyle {
    final boolean night;
    final int page, card, ink, muted, rule, accent, actionInk, tint,
            control, selected, dialog, confirm, cancel, confirmInk, trackOff, warn, danger;
    static final int TITLE=31, SECTION=23, BODY=18, CAPTION=14, BUTTON_TEXT=19;
    static final int BUTTON=62, DIALOG_BUTTON=56, TARGET=48;
    static final int CARD_RADIUS=17, CARD_X=26, CARD_Y=24, DIALOG_X=36, DIALOG_Y=32, DIALOG_RADIUS=24;
    CarStyle(boolean n) {
        night=n;
        page=n?0xFF15161A:0xFFE6E9F0;
        card=n?0xFF191A1F:0xFFDFE3EB;
        ink=n?0xFFCBCED5:0xFF30343B;
        // Slightly stronger secondary/action text on the tinted white theme for legibility.
        muted=n?0xFF8C9099:0xFF535C69;
        rule=n?0xFF2D3036:0xFFD2D6E0;
        accent=n?0xFF089969:0xFF00B277;
        actionInk=n?0xFF6CDDB2:0xFF00694B;
        tint=n?0xFF16382F:0xFFE1F3ED;
        control=n?0xFF232429:0xFFD4D8E2;
        selected=n?0xFF494C57:0xFFFFFFFF;
        dialog=n?0xFF202226:page;
        // Requested deviation from the document: gray confirmation in DAY only.
        confirm=n?0xFFE0E2E6:0xFFBBC3D0;
        cancel=n?0xFF282A2E:0xFFD5D8E3;
        confirmInk=0xFF282D36;
        trackOff=n?0xFF31333A:0xFFB8C1D0;
        warn=n?0xFFF0BD7D:0xFF855115;
        danger=n?0xFFF29A96:0xFF973E37;
    }
}
